package x11

import (
	"encoding/binary"
	"testing"
)

const renderMajor = 130

func (c *testClient) internExisting(name string) uint32 {
	c.t.Helper()
	var payload []byte
	put16(&payload, uint16(len(name)))
	put16(&payload, 0)
	payload = append(payload, name...)
	c.send(opInternAtom, 1, payload)
	return binary.LittleEndian.Uint32(c.reply()[8:])
}

func (c *testClient) sync() {
	c.t.Helper()
	c.internExisting("PRIMARY")
}

func (c *testClient) replySkipEvents() ([]byte, [][]byte) {
	c.t.Helper()
	var events [][]byte
	for {
		head := c.read(32)
		switch head[0] {
		case 0:
			c.t.Fatalf("unexpected X error %d", head[1])
		case 1:
			length := int(binary.LittleEndian.Uint32(head[4:]))
			if length > 0 {
				return append(head, c.read(length*4)...), events
			}
			return head, events
		default:
			events = append(events, head)
		}
	}
}

func (c *testClient) syncSkippingEvents() [][]byte {
	c.t.Helper()
	var payload []byte
	put16(&payload, uint16(len("PRIMARY")))
	put16(&payload, 0)
	payload = append(payload, "PRIMARY"...)
	c.send(opInternAtom, 1, payload)
	_, events := c.replySkipEvents()
	return events
}

func (c *testClient) createTestWindow(id uint32, x, y, w, h int, eventMask uint32, backPixel uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	put32(&payload, rootWindowID)
	put16(&payload, uint16(int16(x)))
	put16(&payload, uint16(int16(y)))
	put16(&payload, uint16(w))
	put16(&payload, uint16(h))
	put16(&payload, 0)
	put16(&payload, 1)
	put32(&payload, 0)
	mask := uint32(cwBackPixel)
	if eventMask != 0 {
		mask |= cwEventMask
	}
	put32(&payload, mask)
	put32(&payload, backPixel)
	if eventMask != 0 {
		put32(&payload, eventMask)
	}
	c.send(opCreateWindow, 0, payload)
}

func (c *testClient) mapTestWindow(id uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	c.send(opMapWindow, 0, payload)
}

func (c *testClient) createGC(id, drawable uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	put32(&payload, drawable)
	put32(&payload, 0)
	c.send(opCreateGC, 0, payload)
}

func (c *testClient) changeGC(id uint32, pairs ...uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	put32(&payload, pairs[0])
	for i := 1; i < len(pairs); i++ {
		put32(&payload, pairs[i])
	}
	c.send(opChangeGC, 0, payload)
}

func testSnapshotPixel(t *testing.T, s *Server, id uint32, x, y int) (byte, byte, byte) {
	t.Helper()
	pix, w, _, ok := s.Snapshot(id)
	if !ok {
		t.Fatalf("snapshot %#x failed", id)
	}
	off := (y*w + x) * 4
	return pix[off], pix[off+1], pix[off+2]
}

func TestWindowManagerReparentsAndMaximizes(t *testing.T) {
	server, c := startTestServer(t)
	state := c.internExisting("_NET_WM_STATE")
	maxH := c.internExisting("_NET_WM_STATE_MAXIMIZED_HORZ")
	maxV := c.internExisting("_NET_WM_STATE_MAXIMIZED_VERT")
	frameExtents := c.internExisting("_NET_FRAME_EXTENTS")

	id := c.base | 1
	c.createTestWindow(id, 20, 30, 100, 50, maskStructureNotify|maskPropertyChange, 0)

	// Every top-level window reports zero decorations.
	var payload []byte
	put32(&payload, id)
	put32(&payload, frameExtents)
	put32(&payload, atomCardinal)
	put32(&payload, 0)
	put32(&payload, 4)
	c.send(opGetProperty, 0, payload)
	prop := c.reply()
	if prop[1] != 32 || binary.LittleEndian.Uint32(prop[8:]) != atomCardinal || binary.LittleEndian.Uint32(prop[16:]) != 4 {
		t.Fatalf("frame extents reply format=%d type=%d n=%d", prop[1], binary.LittleEndian.Uint32(prop[8:]), binary.LittleEndian.Uint32(prop[16:]))
	}
	for i := 0; i < 4; i++ {
		if binary.LittleEndian.Uint32(prop[32+i*4:]) != 0 {
			t.Fatalf("frame extents[%d] = %d", i, binary.LittleEndian.Uint32(prop[32+i*4:]))
		}
	}

	c.mapTestWindow(id)
	events := c.syncSkippingEvents()
	reparented := false
	for _, ev := range events {
		if ev[0]&0x7f == evReparentNotify {
			reparented = true
			if binary.LittleEndian.Uint32(ev[4:]) != id {
				t.Fatalf("reparent window = %#x", binary.LittleEndian.Uint32(ev[4:]))
			}
			if parent := binary.LittleEndian.Uint32(ev[12:]); parent == rootWindowID || parent == 0 {
				t.Fatalf("reparent parent = %#x", parent)
			}
		}
	}
	if !reparented {
		t.Fatal("mapping a top-level window did not send ReparentNotify")
	}
	info, ok := server.WindowInfo(id)
	if !ok || !info.Mapped || info.Width != 100 || info.Height != 50 || info.Maximized {
		t.Fatalf("window info after map = %+v ok=%v", info, ok)
	}
	server.mu.Lock()
	shell := server.windows[id]
	framed := shell != nil && shell.frame != nil && shell.parent == shell.frame &&
		shell.frame.isFrame && shell.frame.frameClient == shell && shell.frame.parent == server.root
	server.mu.Unlock()
	if !framed {
		t.Fatal("top-level window is not parented into a frame under root")
	}

	sendState := func(action, a, b uint32) {
		var p []byte
		put32(&p, rootWindowID)
		put32(&p, 0)
		ev := make([]byte, 32)
		ev[0] = evClientMessage
		ev[1] = 32
		binary.LittleEndian.PutUint32(ev[4:], id)
		binary.LittleEndian.PutUint32(ev[8:], state)
		binary.LittleEndian.PutUint32(ev[12:], action)
		binary.LittleEndian.PutUint32(ev[16:], a)
		binary.LittleEndian.PutUint32(ev[20:], b)
		p = append(p, ev...)
		c.send(opSendEvent, 0, p)
		c.syncSkippingEvents()
	}

	sendState(1, maxH, maxV)
	info, ok = server.WindowInfo(id)
	if !ok || !info.Maximized || info.Width != server.width || info.Height != server.height {
		t.Fatalf("maximized window info = %+v ok=%v", info, ok)
	}
	sendState(0, maxH, maxV)
	info, ok = server.WindowInfo(id)
	if !ok || info.Maximized || info.Width != 100 || info.Height != 50 {
		t.Fatalf("restored window info = %+v ok=%v", info, ok)
	}
}

func TestRenderRepeatAndGradient(t *testing.T) {
	n := 4
	cases := []struct {
		mode byte
		in   int
		want int
		ok   bool
	}{
		{pictRepeatNone, 1, 1, true},
		{pictRepeatNone, 4, 0, false},
		{pictRepeatNormal, -1, 3, true},
		{pictRepeatNormal, 5, 1, true},
		{pictRepeatPad, -2, 0, true},
		{pictRepeatPad, 9, 3, true},
		{pictRepeatReflect, 4, 3, true},
		{pictRepeatReflect, 5, 2, true},
		{pictRepeatReflect, 7, 0, true},
		{pictRepeatReflect, 8, 0, true},
		{pictRepeatReflect, -1, 0, true},
	}
	for _, tc := range cases {
		got, ok := sampleCoord(tc.mode, tc.in, n)
		if got != tc.want || ok != tc.ok {
			t.Errorf("sampleCoord(%d, %d, %d) = %d, %v; want %d, %v", tc.mode, tc.in, n, got, ok, tc.want, tc.ok)
		}
	}

	server, c := startTestServer(t)
	id := c.base | 1
	c.createTestWindow(id, 0, 0, 4, 1, 0, 0)
	c.mapTestWindow(id)
	c.sync()

	dst := c.base | 2
	src := c.base | 3
	var payload []byte
	put32(&payload, dst)
	put32(&payload, id)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload) // CreatePicture

	// Gradient stops are sent as all positions followed by all colors.
	payload = nil
	put32(&payload, src)
	put32(&payload, 0)      // p1.x
	put32(&payload, 0)      // p1.y
	put32(&payload, 4<<16)  // p2.x
	put32(&payload, 0)      // p2.y
	put32(&payload, 2)      // nStops
	put32(&payload, 0)      // position 0
	put32(&payload, 1<<16)  // position 1
	put16(&payload, 0xffff) // stop 0 red
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0xffff)
	put16(&payload, 0) // stop 1 blue
	put16(&payload, 0)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	c.send(renderMajor, 34, payload) // CreateLinearGradient

	// RepeatReflect so out-of-range reads mirror the gradient.
	payload = nil
	put32(&payload, src)
	put32(&payload, 1<<0) // CPRepeat
	put32(&payload, uint32(pictRepeatReflect))
	c.send(renderMajor, 5, payload)

	composite := func(xSrc int) {
		payload = nil
		payload = append(payload, pictOpSrc, 0, 0, 0)
		put32(&payload, src)
		put32(&payload, 0) // mask
		put32(&payload, dst)
		put16(&payload, uint16(int16(xSrc)))
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 4)
		put16(&payload, 1)
		c.send(renderMajor, 8, payload)
		c.sync()
	}
	composite(0)
	b, g, r := testSnapshotPixel(t, server, id, 0, 0)
	if r != 0xff || g != 0 || b != 0 {
		t.Fatalf("gradient start pixel = %d,%d,%d", r, g, b)
	}
	b, g, r = testSnapshotPixel(t, server, id, 3, 0)
	if r == 0 || b == 0 || g != 0 {
		t.Fatalf("gradient end pixel = %d,%d,%d", r, g, b)
	}
	composite(4)
	b, g, r = testSnapshotPixel(t, server, id, 0, 0)
	if b != 0xff || r != 0 || g != 0 {
		t.Fatalf("reflected gradient start pixel = %d,%d,%d", r, g, b)
	}
}

func TestRenderEmptyClipClipsOutAndClipMaskClears(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	c.createTestWindow(id, 0, 0, 4, 4, 0, 0)
	c.mapTestWindow(id)
	c.sync()

	dst := c.base | 2
	red := c.base | 3
	blue := c.base | 5
	green := c.base | 6
	var payload []byte
	put32(&payload, dst)
	put32(&payload, id)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)

	solid := func(id uint32, r, g, b uint16) {
		payload = nil
		put32(&payload, id)
		put16(&payload, r)
		put16(&payload, g)
		put16(&payload, b)
		put16(&payload, 0xffff)
		c.send(renderMajor, 33, payload)
	}
	solid(red, 0xffff, 0, 0)
	solid(blue, 0, 0, 0xffff)
	solid(green, 0, 0xffff, 0)

	fill := func(src uint32) {
		payload = nil
		payload = append(payload, pictOpSrc, 0, 0, 0)
		put32(&payload, src)
		put32(&payload, 0)
		put32(&payload, dst)
		for i := 0; i < 6; i++ {
			put16(&payload, 0)
		}
		put16(&payload, 4)
		put16(&payload, 4)
		c.send(renderMajor, 8, payload)
	}
	clip := func(rects ...uint16) {
		payload = nil
		put32(&payload, dst)
		put16(&payload, 0)
		put16(&payload, 0)
		for _, v := range rects {
			put16(&payload, v)
		}
		c.send(renderMajor, 6, payload)
	}
	fill(red)
	c.sync()
	if _, g, _ := testSnapshotPixel(t, server, id, 3, 3); g != 0 {
		t.Fatal("background fill failed")
	}

	// A one-pixel clip restricts the fill to (0, 0).
	clip(0, 0, 1, 1)
	fill(blue)
	c.sync()
	if b, _, r := testSnapshotPixel(t, server, id, 0, 0); b != 0xff || r != 0 {
		t.Fatalf("pixel (0,0) inside clip = b%d r%d, want blue", b, r)
	}
	if b, _, r := testSnapshotPixel(t, server, id, 3, 3); r != 0xff || b != 0 {
		t.Fatalf("pixel (3,3) outside clip = b%d r%d, want red", b, r)
	}

	// An empty rectangle list is an empty clip: nothing is drawn.
	clip()
	fill(green)
	c.sync()
	if _, _, r := testSnapshotPixel(t, server, id, 3, 3); r != 0xff {
		t.Fatal("empty clip list drew over the picture")
	}

	// Clearing the clip with CPClipMask=None (what cairo sends) restores
	// full-surface drawing.
	payload = nil
	put32(&payload, dst)
	put32(&payload, 1<<6) // CPClipMask
	put32(&payload, 0)
	c.send(renderMajor, 5, payload)
	fill(green)
	c.sync()
	if _, g, r := testSnapshotPixel(t, server, id, 3, 3); g != 0xff || r != 0 {
		t.Fatalf("pixel after CPClipMask=None = r%d g%d, want green", r, g)
	}

	// CreateCursor must be accepted, not rejected as BadRequest.
	payload = nil
	put32(&payload, c.base|4)
	put32(&payload, red)
	put16(&payload, 0)
	put16(&payload, 0)
	c.send(renderMajor, 27, payload)
	c.sync()
}

func TestRenderClipRectanglesFollowClipOrigin(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	c.createTestWindow(id, 0, 0, 8, 8, 0, 0)
	c.mapTestWindow(id)
	c.sync()

	dst := c.base | 2
	red := c.base | 3
	blue := c.base | 4
	var payload []byte
	put32(&payload, dst)
	put32(&payload, id)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)
	for _, solid := range []struct {
		id      uint32
		r, g, b uint16
	}{
		{red, 0xffff, 0, 0},
		{blue, 0, 0, 0xffff},
	} {
		payload = nil
		put32(&payload, solid.id)
		put16(&payload, solid.r)
		put16(&payload, solid.g)
		put16(&payload, solid.b)
		put16(&payload, 0xffff)
		c.send(renderMajor, 33, payload)
	}
	fill := func(src uint32) {
		payload = nil
		payload = append(payload, pictOpSrc, 0, 0, 0)
		put32(&payload, src)
		put32(&payload, 0)
		put32(&payload, dst)
		for i := 0; i < 6; i++ {
			put16(&payload, 0)
		}
		put16(&payload, 8)
		put16(&payload, 8)
		c.send(renderMajor, 8, payload)
		c.sync()
	}

	// Rect (1,2,4,4) at origin (3,4) covers (4,6)-(7,9), clipped to the
	// 8x8 drawable.
	payload = nil
	put32(&payload, dst)
	put16(&payload, 3)
	put16(&payload, 4)
	put16(&payload, 1)
	put16(&payload, 2)
	put16(&payload, 4)
	put16(&payload, 4)
	c.send(renderMajor, 6, payload)
	fill(red)
	if _, _, r := testSnapshotPixel(t, server, id, 4, 6); r != 0xff {
		t.Fatalf("pixel (4,6) should be inside the translated clip")
	}
	if _, _, r := testSnapshotPixel(t, server, id, 3, 6); r == 0xff {
		t.Fatalf("pixel (3,6) should be outside the translated clip")
	}

	// Changing the clip origin moves the same rectangles to (1,2)-(4,5).
	payload = nil
	put32(&payload, dst)
	put32(&payload, (1<<4)|(1<<5)) // CPClipXOrigin | CPClipYOrigin
	put32(&payload, 0)
	put32(&payload, 0)
	c.send(renderMajor, 5, payload)
	fill(blue)
	if b, _, _ := testSnapshotPixel(t, server, id, 1, 2); b != 0xff {
		t.Fatalf("pixel (1,2) should be inside the re-origined clip")
	}
	if b, _, _ := testSnapshotPixel(t, server, id, 5, 5); b == 0xff {
		t.Fatalf("pixel (5,5) should be outside the re-origined clip")
	}
}

func TestGCClipStateAndCopyAreaAfterReset(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	c.createTestWindow(id, 0, 0, 20, 20, 0, 0)
	c.mapTestWindow(id)
	c.sync()

	gc := c.base | 2
	c.createGC(gc, id)
	c.changeGC(gc, gcForeground, 0xff0000)
	fill := func(x, y, w, h uint16) {
		var p []byte
		put32(&p, id)
		put32(&p, gc)
		put16(&p, x)
		put16(&p, y)
		put16(&p, w)
		put16(&p, h)
		c.send(opPolyFillRectangle, 0, p)
		c.sync()
	}
	fill(0, 0, 20, 20)

	setClip := func(xOrigin, yOrigin int16, rects ...int16) {
		var p []byte
		put32(&p, gc)
		put16(&p, uint16(xOrigin))
		put16(&p, uint16(yOrigin))
		for _, v := range rects {
			put16(&p, uint16(v))
		}
		c.send(opSetClipRectangles, 0, p)
		c.sync()
	}
	setClip(3, 4, 1, 2, 4, 4)
	c.changeGC(gc, gcForeground, 0x0000ff)
	fill(0, 0, 20, 20)
	if b, _, r := testSnapshotPixel(t, server, id, 4, 6); b != 0xff || r != 0 {
		t.Fatalf("(4,6) inside clip = b%d r%d, want blue", b, r)
	}
	if b, _, r := testSnapshotPixel(t, server, id, 3, 6); r != 0xff || b != 0 {
		t.Fatalf("(3,6) outside clip = b%d r%d, want red", b, r)
	}

	// ChangeGC clip origin moves the clip rectangles to (1,2)-(4,5).
	c.changeGC(gc, gcClipXOrigin|gcClipYOrigin, 0, 0)
	c.changeGC(gc, gcForeground, 0x00ff00)
	fill(0, 0, 20, 20)
	if _, g, _ := testSnapshotPixel(t, server, id, 1, 2); g != 0xff {
		t.Fatal("(1,2) should be inside the re-origined clip")
	}
	if _, g, _ := testSnapshotPixel(t, server, id, 5, 5); g == 0xff {
		t.Fatal("(5,5) should be outside the re-origined clip")
	}

	// An empty clip list clips everything out.
	setClip(0, 0)
	c.changeGC(gc, gcForeground, 0xffff00)
	fill(0, 0, 20, 20)
	if _, _, r := testSnapshotPixel(t, server, id, 1, 2); r == 0xff {
		t.Fatal("empty clip list drew over the window")
	}

	// Clearing the clip with ClipMask=None (ChangeGC) drops the stale clip
	// rectangles too: a following CopyArea must copy the whole rectangle.
	pm := c.base | 3
	var p []byte
	put32(&p, pm)
	put32(&p, id)
	put16(&p, 20)
	put16(&p, 20)
	c.send(opCreatePixmap, 24, p)
	pmGC := c.base | 4
	c.createGC(pmGC, pm)
	c.changeGC(pmGC, gcForeground, 0x00ffffff)
	p = nil
	put32(&p, pm)
	put32(&p, pmGC)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 20)
	put16(&p, 20)
	c.send(opPolyFillRectangle, 0, p)
	c.sync()

	setClip(0, 0, 0, 0, 5, 5)
	c.changeGC(gc, gcForeground, 0x0000ff)
	c.changeGC(gc, gcClipMask, 0)
	p = nil
	put32(&p, pm)
	put32(&p, id)
	put32(&p, gc)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 20)
	put16(&p, 20)
	c.send(opCopyArea, 0, p)
	c.syncSkippingEvents()
	for _, pt := range [][2]int{{0, 0}, {19, 19}, {10, 10}} {
		b, g, r := testSnapshotPixel(t, server, id, pt[0], pt[1])
		if r != 0xff || g != 0xff || b != 0xff {
			t.Fatalf("pixel %v after CopyArea with clip reset = r%d g%d b%d, want white", pt, r, g, b)
		}
	}
}

func TestPutImageBitmapRowPaddingAndStipple(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	c.createTestWindow(id, 0, 0, 24, 2, 0, 0)
	c.mapTestWindow(id)
	c.sync()
	gc := c.base | 2
	c.createGC(gc, id)
	c.changeGC(gc, gcForeground|gcBackground, 0x00ffffff, 0x000000)

	// Two 20-pixel rows, each padded to 32 bits (4 bytes).
	payload := []byte{}
	put32(&payload, id)
	put32(&payload, gc)
	put16(&payload, 20)
	put16(&payload, 2)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 0, 1, 0, 0) // leftPad, depth, pad
	payload = append(payload, 0x01, 0, 0, 0, 0x05, 0, 0, 0)
	c.send(opPutImage, 0, payload) // XYBitmap
	c.sync()
	for _, tc := range []struct {
		x, y int
		want bool
	}{
		{0, 0, true}, {1, 0, false}, {2, 0, false},
		{0, 1, true}, {1, 1, false}, {2, 1, true}, {3, 1, false},
	} {
		_, g, r := testSnapshotPixel(t, server, id, tc.x, tc.y)
		got := g == 0xff && r == 0xff
		if got != tc.want {
			t.Errorf("pixel (%d,%d) lit=%v want %v", tc.x, tc.y, got, tc.want)
		}
	}

	// FillStippled only draws stipple-set pixels; OpaqueStippled also paints
	// the GC background where the stipple is clear.
	stip := c.base | 3
	var p []byte
	put32(&p, stip)
	put32(&p, rootWindowID)
	put16(&p, 2)
	put16(&p, 2)
	c.send(opCreatePixmap, 1, p)
	p = nil
	put32(&p, stip)
	put32(&p, gc)
	put16(&p, 2)
	put16(&p, 2)
	put16(&p, 0)
	put16(&p, 0)
	p = append(p, 0, 1, 0, 0)
	p = append(p, 0x01, 0, 0, 0, 0x02, 0, 0, 0)
	c.send(opPutImage, 0, p)

	fill := func(fillStyle uint32) {
		c.changeGC(gc, gcFillStyle|gcStipple, fillStyle, stip)
		p = nil
		put32(&p, id)
		put32(&p, gc)
		put16(&p, 0)
		put16(&p, 0)
		put16(&p, 2)
		put16(&p, 2)
		c.send(opPolyFillRectangle, 0, p)
		c.sync()
	}
	// Clear target to black first.
	c.changeGC(gc, gcForeground|gcBackground|gcFillStyle, 0, 0, 0)
	p = nil
	put32(&p, id)
	put32(&p, gc)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 2)
	put16(&p, 2)
	c.send(opPolyFillRectangle, 0, p)
	c.sync()
	c.changeGC(gc, gcForeground|gcBackground, 0x00ffffff, 0xff0000)
	fill(2)                                           // FillStippled
	_, g, r := testSnapshotPixel(t, server, id, 1, 0) // stipple clear here
	if g != 0 || r != 0 {
		t.Fatalf("FillStippled painted clear stipple pixel = %d,%d", r, g)
	}
	fill(3) // FillOpaqueStippled
	_, g, r = testSnapshotPixel(t, server, id, 1, 0)
	if r != 0xff || g != 0 {
		t.Fatalf("FillOpaqueStippled background pixel = r%d g%d", r, g)
	}
}

func TestCompositeGlyphs32BitCount(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	c.createTestWindow(id, 0, 0, 10, 1, 0, 0)
	c.mapTestWindow(id)
	c.sync()

	dst := c.base | 2
	src := c.base | 3
	gsid := c.base | 4
	var payload []byte
	put32(&payload, dst)
	put32(&payload, id)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)

	payload = nil
	put32(&payload, src)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	c.send(renderMajor, 33, payload)

	payload = nil
	put32(&payload, gsid)
	put32(&payload, formatA8)
	c.send(renderMajor, 17, payload)

	payload = nil
	put32(&payload, gsid)
	put32(&payload, 1) // one glyph
	put32(&payload, 1) // glyph id 1
	put16(&payload, 1) // width
	put16(&payload, 1) // height
	put16(&payload, 0) // x
	put16(&payload, 0) // y
	put16(&payload, 1) // xOff
	put16(&payload, 0) // yOff
	payload = append(payload, 0xff, 0, 0, 0)
	c.send(renderMajor, 20, payload)

	// 256 glyph ids make the count exceed one byte, exercising the CARD32
	// count encoding used by CompositeGlyphs32.
	payload = nil
	payload = append(payload, pictOpSrc, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, dst)
	put32(&payload, 0)
	put32(&payload, gsid)
	put16(&payload, 0)
	put16(&payload, 0)
	put32(&payload, 256)
	put16(&payload, 0)
	put16(&payload, 0)
	for i := 0; i < 256; i++ {
		put32(&payload, 1)
	}
	c.send(renderMajor, 25, payload)
	c.sync()

	for x := 0; x < 10; x++ {
		_, g, r := testSnapshotPixel(t, server, id, x, 0)
		if r != 0xff || g != 0xff {
			t.Fatalf("glyph pixel %d not drawn (g=%d r=%d)", x, g, r)
		}
	}
}

func TestRenderCompositeAndGlyphsScaleChannelsIndependently(t *testing.T) {
	server, c := startTestServer(t)
	winID := c.base | 1
	c.createTestWindow(winID, 0, 0, 3, 1, 0, 0)
	c.mapTestWindow(winID)

	dst := c.base | 2
	src := c.base | 3
	maskPix := c.base | 4
	maskPic := c.base | 5
	alphaPix := c.base | 6
	alphaPic := c.base | 7
	srcWithAlphaPix := c.base | 8
	srcWithAlphaPic := c.base | 9
	gcID := c.base | 10
	gsID := c.base | 11
	c.sync()

	// Destination picture backed by the 3x1 window, cleared to opaque white.
	var payload []byte
	put32(&payload, dst)
	put32(&payload, winID)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)

	payload = nil
	payload = append(payload, pictOpSrc, 0, 0, 0)
	put32(&payload, dst)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 3)
	put16(&payload, 1)
	c.send(renderMajor, 26, payload)

	// Solid opaque dark-neutral source (#2e3436, typical GTK3 text color).
	payload = nil
	put32(&payload, src)
	put16(&payload, 0x2e2e)
	put16(&payload, 0x3434)
	put16(&payload, 0x3636)
	put16(&payload, 0xffff)
	c.send(renderMajor, 33, payload)

	// 1. Composite with a partial-alpha A8 mask (maskA = 0x80).
	payload = nil
	put32(&payload, maskPix)
	put32(&payload, winID)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(53, 8, payload) // CreatePixmap depth=8

	payload = nil
	put32(&payload, gcID)
	put32(&payload, maskPix)
	put32(&payload, 0)
	c.send(55, 0, payload) // CreateGC

	payload = nil
	put32(&payload, maskPix)
	put32(&payload, gcID)
	put16(&payload, 1)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 0, 8, 0, 0)
	payload = append(payload, 0x80, 0, 0, 0)
	c.send(72, 2, payload) // PutImage ZPixmap

	payload = nil
	put32(&payload, maskPic)
	put32(&payload, maskPix)
	put32(&payload, formatA8)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, maskPic)
	put32(&payload, dst)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(renderMajor, 8, payload)

	// 2. CompositeGlyphs with partial coverage (0x80).
	payload = nil
	put32(&payload, gsID)
	put32(&payload, formatA8)
	c.send(renderMajor, 17, payload)

	payload = nil
	put32(&payload, gsID)
	put32(&payload, 1) // one glyph
	put32(&payload, 1) // glyph id 1
	put16(&payload, 1) // width
	put16(&payload, 1) // height
	put16(&payload, 0) // x
	put16(&payload, 0) // y
	put16(&payload, 1) // xOff
	put16(&payload, 0) // yOff
	payload = append(payload, 0x80, 0, 0, 0)
	c.send(renderMajor, 20, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, dst)
	put32(&payload, 0)
	put32(&payload, gsID)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 1, 0, 0, 0)
	put16(&payload, 1) // dx=1
	put16(&payload, 0)
	payload = append(payload, 1, 0, 0, 0) // glyph id 1 (8-bit)
	c.send(renderMajor, 23, payload)

	// 3. Composite with src alphaMap (alpha = 0x80).
	payload = nil
	put32(&payload, alphaPix)
	put32(&payload, winID)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(53, 8, payload)

	payload = nil
	put32(&payload, alphaPix)
	put32(&payload, gcID)
	put16(&payload, 1)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 0, 8, 0, 0)
	payload = append(payload, 0x80, 0, 0, 0)
	c.send(72, 2, payload)

	payload = nil
	put32(&payload, alphaPic)
	put32(&payload, alphaPix)
	put32(&payload, formatA8)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)

	payload = nil
	put32(&payload, srcWithAlphaPix)
	put32(&payload, winID)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(53, 24, payload)

	payload = nil
	put32(&payload, srcWithAlphaPix)
	put32(&payload, gcID)
	put16(&payload, 1)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 0, 24, 0, 0)
	put32(&payload, 0x002e3436)
	c.send(72, 2, payload)

	payload = nil
	put32(&payload, srcWithAlphaPic)
	put32(&payload, srcWithAlphaPix)
	put32(&payload, formatRGB24)
	put32(&payload, 1<<1) // CPAlphaMap
	put32(&payload, alphaPic)
	c.send(renderMajor, 4, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, srcWithAlphaPic)
	put32(&payload, 0)
	put32(&payload, dst)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 2)
	put16(&payload, 0)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(renderMajor, 8, payload)
	c.sync()

	// All three paths composite #2e3436 at 0x80/0xff over white (#ffffff):
	// expected per channel ~ 0x2e*128/255 + 255*(1 - 128/255) = ~150 (0x96).
	// Packed integer multiplication lets high-channel carries bleed into G/B,
	// producing strongly saturated blue/green pixels instead of neutral gray.
	labels := []string{"Composite+mask", "CompositeGlyphs", "Composite+alphaMap"}
	for x, label := range labels {
		b, g, r := testSnapshotPixel(t, server, winID, x, 0)
		if r < 140 || r > 165 || g < 140 || g > 165 || b < 140 || b > 165 {
			t.Fatalf("%s produced corrupted pixel RGB=(%d,%d,%d), expected neutral gray around (150,153,154)", label, r, g, b)
		}
	}
}

func TestRenderA1AndA4GlyphsUseLSBFirstOrder(t *testing.T) {
	server, c := startTestServer(t)
	winID := c.base | 1
	c.createTestWindow(winID, 0, 0, 12, 2, 0, 0)
	c.mapTestWindow(winID)

	dst := c.base | 2
	src := c.base | 3
	gsA1 := c.base | 4
	gsA4 := c.base | 5
	c.sync()

	// Destination picture cleared to opaque white.
	var payload []byte
	put32(&payload, dst)
	put32(&payload, winID)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)

	payload = nil
	payload = append(payload, pictOpSrc, 0, 0, 0)
	put32(&payload, dst)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 12)
	put16(&payload, 2)
	c.send(renderMajor, 26, payload)

	// Solid opaque black source.
	payload = nil
	put32(&payload, src)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0xffff)
	c.send(renderMajor, 33, payload)

	// A1 glyph (10x1): pixels 1 0 1 1 0 0 0 0 | 0 1 packed LSB-first.
	// bitmapBitOrder is advertised as LeastSignificant (0).
	payload = nil
	put32(&payload, gsA1)
	put32(&payload, formatA1)
	c.send(renderMajor, 17, payload)

	payload = nil
	put32(&payload, gsA1)
	put32(&payload, 1)
	put32(&payload, 1)
	put16(&payload, 10)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 10)
	put16(&payload, 0)
	payload = append(payload, 0x0d, 0x02, 0, 0)
	c.send(renderMajor, 20, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, dst)
	put32(&payload, 0)
	put32(&payload, gsA1)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 1, 0, 0, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 1, 0, 0, 0)
	c.send(renderMajor, 23, payload)

	// A4 glyph (4x1): nibbles 0x0, 0xf, 0x5, 0xa packed LSB-first (even=low, odd=high).
	payload = nil
	put32(&payload, gsA4)
	put32(&payload, formatA4)
	c.send(renderMajor, 17, payload)

	payload = nil
	put32(&payload, gsA4)
	put32(&payload, 1)
	put32(&payload, 1)
	put16(&payload, 4)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 4)
	put16(&payload, 0)
	payload = append(payload, 0xf0, 0xa5, 0, 0)
	c.send(renderMajor, 20, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, dst)
	put32(&payload, 0)
	put32(&payload, gsA4)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 1, 0, 0, 0)
	put16(&payload, 0)
	put16(&payload, 1)
	payload = append(payload, 1, 0, 0, 0)
	c.send(renderMajor, 23, payload)
	c.sync()

	wantA1 := []byte{0, 255, 0, 0, 255, 255, 255, 255, 255, 0}
	for x, want := range wantA1 {
		b, g, r := testSnapshotPixel(t, server, winID, x, 0)
		if r != want || g != want || b != want {
			t.Fatalf("A1 glyph pixel x=%d = rgb(%d,%d,%d), want gray %d", x, r, g, b, want)
		}
	}
	// Coverage 0, 255, 85, 170 over white produces ~255, 0, 170, 85.
	wantA4 := []byte{255, 0, 170, 85}
	for x, want := range wantA4 {
		b, g, r := testSnapshotPixel(t, server, winID, x, 1)
		diff := int(r) - int(want)
		if diff < -2 || diff > 2 || g != r || b != r {
			t.Fatalf("A4 glyph pixel x=%d = rgb(%d,%d,%d), want gray ~%d", x, r, g, b, want)
		}
	}
}

func TestLookupColorResolvesRGBDatabaseAndHexForms(t *testing.T) {
	_, c := startTestServer(t)
	lookup := func(name string) (exact [3]uint16, screen [3]uint16, errCode byte) {
		var payload []byte
		put32(&payload, 0) // colormap
		put16(&payload, uint16(len(name)))
		put16(&payload, 0)
		payload = append(payload, name...)
		c.send(opLookupColor, 0, payload)
		head := c.read(32)
		if head[0] == 0 {
			return exact, screen, head[1]
		}
		read16 := func(off int) uint16 { return binary.LittleEndian.Uint16(head[off:]) }
		exact = [3]uint16{read16(8), read16(10), read16(12)}
		screen = [3]uint16{read16(14), read16(16), read16(18)}
		return exact, screen, 0
	}
	cases := []struct {
		name string
		rgb  [3]uint16
	}{
		{"grey85", [3]uint16{217 * 257, 217 * 257, 217 * 257}},
		{"Gray85", [3]uint16{217 * 257, 217 * 257, 217 * 257}},
		{"ghost white", [3]uint16{248 * 257, 248 * 257, 255 * 257}},
		{"GhostWhite", [3]uint16{248 * 257, 248 * 257, 255 * 257}},
		{"black", [3]uint16{0, 0, 0}},
		{"#f00", [3]uint16{0xffff, 0, 0}},
		{"#123456", [3]uint16{0x1212, 0x3434, 0x5656}},
		{"rgb:ff/80/00", [3]uint16{0xffff, 0x8080, 0}},
	}
	for _, tc := range cases {
		exact, screen, errCode := lookup(tc.name)
		if errCode != 0 {
			t.Fatalf("LookupColor(%q) failed with error %d", tc.name, errCode)
		}
		if exact != tc.rgb || screen != tc.rgb {
			t.Errorf("LookupColor(%q) = exact %v screen %v; want %v", tc.name, exact, screen, tc.rgb)
		}
	}
	if _, _, errCode := lookup("notacolorname"); errCode != errBadName {
		t.Errorf("LookupColor(unknown) error = %d; want BadName", errCode)
	}

	var payload []byte
	put32(&payload, 0) // colormap
	put16(&payload, uint16(len("grey85")))
	put16(&payload, 0)
	payload = append(payload, "grey85"...)
	c.send(opAllocNamedColor, 0, payload)
	rep, _ := c.replySkipEvents()
	if got := binary.LittleEndian.Uint32(rep[8:]); got != 0xd9d9d9 {
		t.Errorf("AllocNamedColor(grey85) pixel = %#x; want 0xd9d9d9", got)
	}
	if got := binary.LittleEndian.Uint16(rep[12:]); got != 217*257 {
		t.Errorf("AllocNamedColor(grey85) exact red = %d; want %d", got, 217*257)
	}
}

func TestRenderAcceptsAnimCursorTrapsAndIndexedQuery(t *testing.T) {
	_, c := startTestServer(t)
	id := c.base | 1
	c.createTestWindow(id, 0, 0, 4, 4, 0, 0)
	c.mapTestWindow(id)

	// A core cursor to animate.
	cur := c.base | 2
	var payload []byte
	put32(&payload, cur)
	put32(&payload, 0) // source
	put32(&payload, 0) // mask
	for i := 0; i < 6; i++ {
		put16(&payload, 0)
	}
	c.send(opCreateCursor, 0, payload)

	anim := c.base | 3
	payload = nil
	put32(&payload, anim)
	put32(&payload, cur)
	put32(&payload, 50)
	put32(&payload, cur)
	put32(&payload, 100)
	c.send(renderMajor, 31, payload) // CreateAnimCursor
	c.sync()

	dst := c.base | 4
	payload = nil
	put32(&payload, dst)
	put32(&payload, id)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload) // CreatePicture

	payload = nil
	put32(&payload, dst)
	put16(&payload, 0) // x offset
	put16(&payload, 0) // y offset
	// One trap: y1, y2, x1, x2.
	put16(&payload, 0)
	put16(&payload, 4)
	put32(&payload, 0)
	put32(&payload, 4<<16)
	c.send(renderMajor, 32, payload) // AddTraps
	c.sync()

	// Only direct formats exist, so index values are a BadMatch as on Xorg.
	payload = nil
	put32(&payload, formatRGB24)
	c.send(renderMajor, 2, payload) // QueryPictIndexValues
	head := c.read(32)
	if head[0] != 0 || head[1] != errBadMatch {
		t.Fatalf("QueryPictIndexValues = type %d code %d; want BadMatch", head[0], head[1])
	}

	// An animated cursor naming a cursor that does not exist is BadCursor.
	payload = nil
	put32(&payload, c.base|5)
	put32(&payload, c.base|0x7fff)
	put32(&payload, 10)
	c.send(renderMajor, 31, payload)
	payload = nil
	put16(&payload, uint16(len("PRIMARY")))
	put16(&payload, 0)
	payload = append(payload, "PRIMARY"...)
	c.send(opInternAtom, 1, payload)
	head = c.read(32)
	if head[0] != 0 || head[1] != errBadCursor {
		t.Fatalf("CreateAnimCursor with missing cursor = type %d code %d; want BadCursor", head[0], head[1])
	}
	if reply := c.read(32); reply[0] != 1 {
		t.Fatalf("InternAtom sync reply type = %d; want 1", reply[0])
	}
}

func TestCopyPlaneConvertsBitmapAndCopyAreaRequiresMatchingDepth(t *testing.T) {
	server, c := startTestServer(t)
	win := c.base | 1
	c.createTestWindow(win, 0, 0, 8, 8, 0, 0)
	c.mapTestWindow(win)

	bitmap := c.base | 2
	var payload []byte
	put32(&payload, bitmap)
	put32(&payload, win)
	put16(&payload, 4)
	put16(&payload, 2)
	put16(&payload, 0)
	c.send(opCreatePixmap, 1, payload) // depth 1

	gc := c.base | 3
	c.createGC(gc, win)
	c.changeGC(gc, gcForeground|gcBackground, 0xff0000, 0x0000ff) // foreground red, background blue

	// One Bitmap PutImage row: pixels 1 0 1 0 starting at x=0.
	payload = nil
	put32(&payload, bitmap)
	put32(&payload, gc)
	put16(&payload, 4)                    // width
	put16(&payload, 1)                    // height
	put16(&payload, 0)                    // x
	put16(&payload, 0)                    // y
	payload = append(payload, 0, 1, 0, 0) // left pad, depth, pad
	payload = append(payload, 0b00000101, 0, 0, 0)
	c.send(opPutImage, 0, payload) // XYBitmap

	payload = nil
	put32(&payload, bitmap)
	put32(&payload, win)
	put32(&payload, gc)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 2) // dst x
	put16(&payload, 2) // dst y
	put16(&payload, 4)
	put16(&payload, 1)
	put32(&payload, 1) // plane
	c.send(opCopyPlane, 0, payload)
	c.syncSkippingEvents()

	want := [][3]byte{
		{0, 0, 0xff}, // pixel 0: background blue
		{0xff, 0, 0}, // pixel 1: foreground red
		{0, 0, 0xff},
		{0xff, 0, 0},
	}
	for dx, w := range want {
		b, g, r := testSnapshotPixel(t, server, win, 2+dx, 2)
		if r != w[0] || g != w[1] || b != w[2] {
			t.Errorf("CopyPlane pixel %d = %d,%d,%d; want %d,%d,%d", dx, r, g, b, w[0], w[1], w[2])
		}
	}

	// A plane that is not a single bit is BadValue.
	payload = nil
	put32(&payload, bitmap)
	put32(&payload, win)
	put32(&payload, gc)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 4)
	put16(&payload, 1)
	put32(&payload, 3) // two bits
	c.send(opCopyPlane, 0, payload)
	head := c.read(32)
	if head[0] != 0 || head[1] != errBadValue {
		t.Fatalf("CopyPlane with two-bit plane = type %d code %d; want BadValue", head[0], head[1])
	}

	// CopyArea still rejects mismatched depths.
	payload = nil
	put32(&payload, bitmap)
	put32(&payload, win)
	put32(&payload, gc)
	for i := 0; i < 4; i++ {
		put16(&payload, 0)
	}
	put16(&payload, 4)
	put16(&payload, 1)
	c.send(opCopyArea, 0, payload)
	head = c.read(32)
	if head[0] != 0 || head[1] != errBadMatch {
		t.Fatalf("CopyArea across depths = type %d code %d; want BadMatch", head[0], head[1])
	}
}

func TestVisibilityNotifyReportsObscuringSiblings(t *testing.T) {
	_, c := startTestServer(t)
	top := c.base | 1
	c.createTestWindow(top, 0, 0, 20, 20, maskVisibilityChange, 0)
	c.mapTestWindow(top)

	visEvents := func(events [][]byte, win uint32) []byte {
		var states []byte
		for _, ev := range events {
			if ev[0] == evVisibilityNotify && binary.LittleEndian.Uint32(ev[4:]) == win {
				states = append(states, ev[8])
			}
		}
		return states
	}

	// The mapped top-level reports that it is unobscured (Tk waits for this).
	if got := visEvents(c.syncSkippingEvents(), top); len(got) != 1 || got[0] != visibilityUnobscured {
		t.Fatalf("top-level visibility after map = %v; want [%d]", got, visibilityUnobscured)
	}

	a := c.base | 2
	c.createTestWindow(a, 0, 0, 10, 10, maskVisibilityChange, 0)
	// CreateWindow parents to the root; reparent it under the top to make
	// it a child window.
	var payload []byte
	put32(&payload, a)
	put32(&payload, top)
	put16(&payload, 0)
	put16(&payload, 0)
	c.send(opReparentWindow, 0, payload)
	c.mapTestWindow(a)
	if got := visEvents(c.syncSkippingEvents(), a); len(got) != 1 || got[0] != visibilityUnobscured {
		t.Fatalf("child visibility after map = %v; want [%d]", got, visibilityUnobscured)
	}

	b := c.base | 3
	c.createTestWindow(b, 0, 0, 10, 10, 0, 0)
	payload = nil
	put32(&payload, b)
	put32(&payload, top)
	put16(&payload, 0)
	put16(&payload, 0)
	c.send(opReparentWindow, 0, payload)
	c.mapTestWindow(b)
	if got := visEvents(c.syncSkippingEvents(), a); len(got) != 1 || got[0] != visibilityFullyObscured {
		t.Fatalf("obscured child visibility = %v; want [%d]", got, visibilityFullyObscured)
	}

	payload = nil
	put32(&payload, b)
	c.send(opUnmapWindow, 0, payload)
	if got := visEvents(c.syncSkippingEvents(), a); len(got) != 1 || got[0] != visibilityUnobscured {
		t.Fatalf("uncovered child visibility = %v; want [%d]", got, visibilityUnobscured)
	}
}

// coreRepliesUntilSync sends one request and an InternAtom sync, then counts
// the replies and errors carrying the request's sequence number. A request
// that is answered with neither shows up as 0/0 instead of a hang.
func (c *testClient) coreRepliesUntilSync(seq *uint16, opcode, data byte, payload []byte) (replies, errs int, codes []byte) {
	c.t.Helper()
	c.send(opcode, data, payload)
	*seq++
	want := *seq
	var name []byte
	put16(&name, uint16(len("PRIMARY")))
	put16(&name, 0)
	name = append(name, "PRIMARY"...)
	c.send(opInternAtom, 1, name)
	*seq++
	for {
		head := c.read(32)
		got := binary.LittleEndian.Uint16(head[2:])
		switch head[0] {
		case 0:
			if got == want {
				errs++
				codes = append(codes, head[1])
			}
		case 1:
			if length := int(binary.LittleEndian.Uint32(head[4:])); length > 0 {
				c.read(length * 4)
			}
			if got == *seq {
				return replies, errs, codes
			}
			if got == want {
				replies++
			}
		}
	}
}

// Xlib and xcb block in a synchronous call until its reply or error arrives,
// and match replies to requests by sequence number. Every core request that
// has a reply must get exactly one answer, and no other request may get a
// reply. Chromium hung at startup on an unanswered GetPointerMapping (#3611).
func TestCoreRequestsAnswerAsProtocolSpecifies(t *testing.T) {
	_, c := startTestServer(t)
	hasReply := map[byte]bool{
		opGetWindowAttributes: true, opGetGeometry: true, opQueryTree: true,
		opInternAtom: true, opGetAtomName: true, opGetProperty: true,
		opListProperties: true, opGetSelectionOwner: true, opGrabPointer: true,
		opGrabKeyboard: true, opQueryPointer: true, opGetMotionEvents: true,
		opTranslateCoordinates: true, opGetInputFocus: true, opQueryKeymap: true,
		opQueryFont: true, opQueryTextExtents: true, opListFonts: true,
		opListFontsWithInfo: true, opGetFontPath: true, opGetImage: true,
		opListInstalledColormaps: true, opAllocColor: true, opAllocNamedColor: true,
		opAllocColorCells: true, opAllocColorPlanes: true, opQueryColors: true,
		opLookupColor: true, opQueryBestSize: true, opQueryExtension: true,
		opListExtensions: true, opGetKeyboardMapping: true, opGetKeyboardControl: true,
		opGetPointerControl: true, opGetScreenSaver: true, opListHosts: true,
		opSetPointerMapping: true, opGetPointerMapping: true,
		opSetModifierMapping: true, opGetModifierMapping: true,
	}
	var seq uint16
	payload := make([]byte, 28)
	for op := 1; op <= opNoOperation; op++ {
		opcode := byte(op)
		replies, errs, codes := c.coreRepliesUntilSync(&seq, opcode, 0, payload)
		switch {
		case op > opGetModifierMapping && op < opNoOperation:
			if replies != 0 || errs != 1 || codes[0] != errBadRequest {
				t.Errorf("unassigned opcode %d: replies=%d errors=%v; want one BadRequest", op, replies, codes)
			}
		case hasReply[opcode]:
			// ListFontsWithInfo answers with one reply per font plus a terminator.
			if errs > 1 || (errs == 0 && replies == 0) || (errs == 1 && replies != 0) ||
				(opcode != opListFontsWithInfo && replies > 1) {
				t.Errorf("opcode %d: replies=%d errors=%v; want exactly one reply or error", op, replies, codes)
			}
		default:
			if replies != 0 || errs > 1 {
				t.Errorf("opcode %d has no reply but got replies=%d errors=%v", op, replies, codes)
			}
		}
	}
}

func (c *testClient) setPointerMapping(m []byte) byte {
	c.t.Helper()
	c.send(opSetPointerMapping, byte(len(m)), m)
	rep, _ := c.replySkipEvents()
	return rep[1]
}

func (c *testClient) pointerMapping() []byte {
	c.t.Helper()
	c.send(opGetPointerMapping, 0, nil)
	rep, _ := c.replySkipEvents()
	return rep[32 : 32+int(rep[1])]
}

// A left-handed `xmodmap -e "pointer = 3 2 1"` swaps the buttons reported to
// clients, and a remap of a button that is held down is refused as Busy.
func TestSetPointerMappingRemapsDeliveredButtons(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	c.createWindow(id, 0, 0, 100, 100, maskButtonPress|maskButtonRelease|maskStructureNotify)
	var payload []byte
	put32(&payload, id)
	c.send(opMapWindow, 0, payload)
	c.nextEvent(evMapNotify)

	identity := c.pointerMapping()
	if len(identity) < 3 {
		t.Fatalf("pointer mapping has %d buttons", len(identity))
	}
	for i, b := range identity {
		if int(b) != i+1 {
			t.Fatalf("default pointer mapping = %v; want identity", identity)
		}
	}

	swapped := append([]byte(nil), identity...)
	swapped[0], swapped[2] = 3, 1
	if status := c.setPointerMapping(swapped); status != 0 {
		t.Fatalf("SetPointerMapping status = %d", status)
	}
	if ev := c.nextEvent(evMappingNotify); ev[4] != 2 {
		t.Fatalf("MappingNotify request = %d; want MappingPointer", ev[4])
	}
	server.SendPointer(id, 10, 10, 1) // physical left
	if ev := c.nextEvent(evButtonPress); ev[1] != 3 {
		t.Fatalf("left button delivered as %d; want 3", ev[1])
	}

	if status := c.setPointerMapping(identity); status != 1 {
		t.Fatalf("remapping a held button: status = %d; want MappingBusy", status)
	}
	if got := c.pointerMapping(); got[0] != 3 {
		t.Fatalf("busy remap changed the mapping to %v", got)
	}
	server.SendPointer(id, 10, 10, 0)
	if ev := c.nextEvent(evButtonRelease); ev[1] != 3 || binary.LittleEndian.Uint16(ev[28:]) != 1<<10 {
		t.Fatalf("release detail=%d state=%#x; want button 3 with Button3Mask", ev[1], binary.LittleEndian.Uint16(ev[28:]))
	}
}

func TestRenderARGB32GlyphsAndComponentAlpha(t *testing.T) {
	server, c := startTestServer(t)
	winID := c.base | 1
	c.createTestWindow(winID, 0, 0, 6, 2, 0, 0)
	c.mapTestWindow(winID)

	dst := c.base | 2
	src := c.base | 3
	gsID := c.base | 4
	maskPix := c.base | 5
	maskPic := c.base | 6
	gcID := c.base | 7
	a8Pix := c.base | 8
	a8Pic := c.base | 9
	a8GC := c.base | 10
	argbPix := c.base | 11
	argbDst := c.base | 12
	c.sync()

	// Destination picture backed by the 6x2 window, cleared to opaque white.
	var payload []byte
	put32(&payload, dst)
	put32(&payload, winID)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)

	payload = nil
	payload = append(payload, pictOpSrc, 0, 0, 0)
	put32(&payload, dst)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0xffff)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 6)
	put16(&payload, 2)
	c.send(renderMajor, 26, payload)

	// Solid opaque #2e3436 source.
	payload = nil
	put32(&payload, src)
	put16(&payload, 0x2e2e)
	put16(&payload, 0x3434)
	put16(&payload, 0x3636)
	put16(&payload, 0xffff)
	c.send(renderMajor, 33, payload)

	// 1. ARGB32 glyph set with two consecutive glyphs (1x1 + 0x0 space + 2x1)
	// so stride/framing and empty-glyph advance are all exercised.
	payload = nil
	put32(&payload, gsID)
	put32(&payload, formatARGB32)
	c.send(renderMajor, 17, payload)

	payload = nil
	put32(&payload, gsID)
	put32(&payload, 3)
	put32(&payload, 1) // id 1: 1x1 component-alpha pixel
	put32(&payload, 2) // id 2: 0x0 space with xOff=1
	put32(&payload, 3) // id 3: 2x1 pixel pair (0xff000000 empty + 0xff0080ff subpixel)
	// glyph 1 info
	put16(&payload, 1)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 1)
	put16(&payload, 0)
	// glyph 2 info (0x0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 1)
	put16(&payload, 0)
	// glyph 3 info (2x1)
	put16(&payload, 2)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 2)
	put16(&payload, 0)
	// glyph 1 data: full R=255, G=0, B=0 with A=255
	put32(&payload, 0xffff0000)
	// glyph 3 data: empty background (A=255, RGB=0) followed by R=0, G=128, B=255
	put32(&payload, 0xff000000)
	put32(&payload, 0xff0080ff)
	c.send(renderMajor, 20, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, dst)
	put32(&payload, 0)
	put32(&payload, gsID)
	put16(&payload, 0)
	put16(&payload, 0)
	put32(&payload, 3)
	put16(&payload, 0)
	put16(&payload, 0)
	put32(&payload, 1)
	put32(&payload, 2)
	put32(&payload, 3)
	c.send(renderMajor, 25, payload)

	// 2. Transparent ARGB32 destination: empty LCD glyph background (0xff000000)
	// must leave destination alpha and color untouched at 0x00000000.
	payload = nil
	put32(&payload, argbPix)
	put32(&payload, winID)
	put16(&payload, 2)
	put16(&payload, 1)
	c.send(53, 32, payload) // CreatePixmap depth=32

	payload = nil
	put32(&payload, argbDst)
	put32(&payload, argbPix)
	put32(&payload, formatARGB32)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, argbDst)
	put32(&payload, 0)
	put32(&payload, gsID)
	put16(&payload, 0)
	put16(&payload, 0)
	put32(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	put32(&payload, 3)
	c.send(renderMajor, 25, payload)

	// 3. Composite with ARGB32 componentAlpha=1 mask at (4, 0).
	payload = nil
	put32(&payload, maskPix)
	put32(&payload, winID)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(53, 32, payload)

	payload = nil
	put32(&payload, gcID)
	put32(&payload, maskPix)
	put32(&payload, 0)
	c.send(55, 0, payload)

	payload = nil
	put32(&payload, maskPix)
	put32(&payload, gcID)
	put16(&payload, 1)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 0, 32, 0, 0)
	put32(&payload, 0xff0080ff)
	c.send(72, 2, payload)

	payload = nil
	put32(&payload, maskPic)
	put32(&payload, maskPix)
	put32(&payload, formatARGB32)
	put32(&payload, 1<<12) // CPComponentAlpha
	put32(&payload, 1)
	c.send(renderMajor, 4, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, maskPic)
	put32(&payload, dst)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 4)
	put16(&payload, 0)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(renderMajor, 8, payload)

	// 4. Composite with A8 mask that also sets componentAlpha=1 must still
	// apply scalar alpha instead of zeroing RGB.
	payload = nil
	put32(&payload, a8Pix)
	put32(&payload, winID)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(53, 8, payload)

	payload = nil
	put32(&payload, a8GC)
	put32(&payload, a8Pix)
	put32(&payload, 0)
	c.send(55, 0, payload)

	payload = nil
	put32(&payload, a8Pix)
	put32(&payload, a8GC)
	put16(&payload, 1)
	put16(&payload, 1)
	put16(&payload, 0)
	put16(&payload, 0)
	payload = append(payload, 0, 8, 0, 0)
	payload = append(payload, 0x80, 0, 0, 0)
	c.send(72, 2, payload)

	payload = nil
	put32(&payload, a8Pic)
	put32(&payload, a8Pix)
	put32(&payload, formatA8)
	put32(&payload, 1<<12)
	put32(&payload, 1)
	c.send(renderMajor, 4, payload)

	payload = nil
	payload = append(payload, pictOpOver, 0, 0, 0)
	put32(&payload, src)
	put32(&payload, a8Pic)
	put32(&payload, dst)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 5)
	put16(&payload, 0)
	put16(&payload, 1)
	put16(&payload, 1)
	c.send(renderMajor, 8, payload)
	c.sync()

	// x=0: glyph 1 mask 0xffff0000 => R=0x2e, G=0xff, B=0xff.
	if b, g, r := testSnapshotPixel(t, server, winID, 0, 0); r != 0x2e || g != 0xff || b != 0xff {
		t.Fatalf("glyph1 RGB=(%d,%d,%d), want (46,255,255)", r, g, b)
	}
	// x=1: skipped by 0x0 space glyph => white.
	// x=2: glyph 3 first pixel 0xff000000 => white.
	for _, x := range []int{1, 2} {
		if b, g, r := testSnapshotPixel(t, server, winID, x, 0); r != 0xff || g != 0xff || b != 0xff {
			t.Fatalf("x=%d RGB=(%d,%d,%d), want white (255,255,255)", x, r, g, b)
		}
	}
	// x=3: glyph 3 second pixel 0xff0080ff => R=255, G~153, B=0x36.
	if b, g, r := testSnapshotPixel(t, server, winID, 3, 0); r != 0xff || g < 145 || g > 160 || b != 0x36 {
		t.Fatalf("glyph3 pixel RGB=(%d,%d,%d), want (255,~153,54)", r, g, b)
	}
	// x=4: Composite with ARGB32 componentAlpha mask 0xff0080ff => R=255, G~153, B=0x36.
	if b, g, r := testSnapshotPixel(t, server, winID, 4, 0); r != 0xff || g < 145 || g > 160 || b != 0x36 {
		t.Fatalf("componentAlpha Composite RGB=(%d,%d,%d), want (255,~153,54)", r, g, b)
	}
	// x=5: Composite with A8 mask (componentAlpha ignored) => neutral gray ~ (150,153,154).
	if b, g, r := testSnapshotPixel(t, server, winID, 5, 0); r < 140 || r > 165 || g < 140 || g > 165 || b < 140 || b > 165 {
		t.Fatalf("A8 mask with componentAlpha RGB=(%d,%d,%d), want neutral gray", r, g, b)
	}

	server.mu.Lock()
	emptyPix := server.pixmaps[argbPix].surf.at(0, 0)
	glyphPix := server.pixmaps[argbPix].surf.at(1, 0)
	server.mu.Unlock()
	if emptyPix != 0 {
		t.Fatalf("empty LCD glyph background stamped transparent pixmap: got %#08x, want 0", emptyPix)
	}
	if glyphPix == 0 || (glyphPix>>24)&0xff != 0xff {
		t.Fatalf("LCD glyph pixel missing on transparent pixmap: got %#08x", glyphPix)
	}
}

func TestClearAreaHonorsExposuresFlag(t *testing.T) {
	server, c := startTestServer(t)
	win := c.base | 1
	gc := c.base | 2
	c.createTestWindow(win, 0, 0, 16, 16, maskExposure, 0xff0000)
	c.createGC(gc, win)
	c.mapTestWindow(win)
	c.syncSkippingEvents()

	fillGreen := func() {
		c.changeGC(gc, gcForeground, 0x00ff00)
		var p []byte
		put32(&p, win)
		put32(&p, gc)
		put16(&p, 0)
		put16(&p, 0)
		put16(&p, 16)
		put16(&p, 16)
		c.send(opPolyFillRectangle, 0, p)
		c.syncSkippingEvents()
	}
	clearWin := func(exposures byte) [][]byte {
		var p []byte
		put32(&p, win)
		put16(&p, 2)
		put16(&p, 3)
		put16(&p, 6)
		put16(&p, 5)
		c.send(opClearArea, exposures, p)
		return c.syncSkippingEvents()
	}

	fillGreen()
	events := filterEvents(clearWin(0), evExpose)
	if len(events) != 0 {
		t.Fatalf("ClearArea(exposures=0) emitted %d Expose events, want 0", len(events))
	}
	if _, g, r := testSnapshotPixel(t, server, win, 2, 3); r != 0xff || g != 0 {
		t.Fatalf("ClearArea(exposures=0) cleared pixel = rgb(%d,%d,_), want red", r, g)
	}

	fillGreen()
	events = filterEvents(clearWin(1), evExpose)
	if len(events) != 1 {
		t.Fatalf("ClearArea(exposures=1) emitted %d Expose events, want 1", len(events))
	}
	ev := events[0]
	gotX := int(binary.LittleEndian.Uint16(ev[8:]))
	gotY := int(binary.LittleEndian.Uint16(ev[10:]))
	gotW := int(binary.LittleEndian.Uint16(ev[12:]))
	gotH := int(binary.LittleEndian.Uint16(ev[14:]))
	if gotX != 2 || gotY != 3 || gotW != 6 || gotH != 5 {
		t.Fatalf("ClearArea(exposures=1) Expose rect = (%d,%d %dx%d), want (2,3 6x5)", gotX, gotY, gotW, gotH)
	}
}

func TestRenderPictureClipMaskUsesPixmapAndPreservesDepth1Semantics(t *testing.T) {
	server, c := startTestServer(t)
	win := c.base | 1
	dstPic := c.base | 2
	maskPix := c.base | 3
	maskGC := c.base | 4
	c.createTestWindow(win, 0, 0, 8, 4, 0, 0)
	c.mapTestWindow(win)

	var p []byte
	put32(&p, dstPic)
	put32(&p, win)
	put32(&p, formatRGB24)
	put32(&p, 0)
	c.send(renderMajor, 4, p) // CreatePicture

	fillPic := func(r, g, b uint16) {
		var payload []byte
		payload = append(payload, pictOpSrc, 0, 0, 0)
		put32(&payload, dstPic)
		put16(&payload, r)
		put16(&payload, g)
		put16(&payload, b)
		put16(&payload, 0xffff)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 8)
		put16(&payload, 4)
		c.send(renderMajor, 26, payload) // FillRectangles
	}
	fillPic(0xffff, 0, 0)

	// Depth-1 clip mask (4x4): pixels 1 1 0 0 on every row, written via PutImage(Bitmap)
	// so gcColor stores 0xff000001 for set bits and 0xff000000 for unset bits.
	p = nil
	put32(&p, maskPix)
	put32(&p, win)
	put16(&p, 4)
	put16(&p, 4)
	c.send(opCreatePixmap, 1, p)
	c.createGC(maskGC, maskPix)
	c.changeGC(maskGC, gcForeground|gcBackground, 1, 0)
	p = nil
	put32(&p, maskPix)
	put32(&p, maskGC)
	put16(&p, 4)
	put16(&p, 4)
	put16(&p, 0)
	put16(&p, 0)
	p = append(p, 0, 1, 0, 0)
	p = append(p,
		0b00000011, 0, 0, 0,
		0b00000011, 0, 0, 0,
		0b00000011, 0, 0, 0,
		0b00000011, 0, 0, 0,
	)
	c.send(opPutImage, 0, p)

	// Set CPClipXOrigin=1, CPClipYOrigin=0, CPClipMask=maskPix, then free
	// the temporary pixmap immediately (as Cairo/XRender clients do).
	p = nil
	put32(&p, dstPic)
	put32(&p, (1<<4)|(1<<5)|(1<<6))
	put32(&p, 1)
	put32(&p, 0)
	put32(&p, maskPix)
	c.send(renderMajor, 5, p) // ChangePicture
	p = nil
	put32(&p, maskPix)
	c.send(opFreePixmap, 0, p)
	fillPic(0, 0, 0xffff)
	c.sync()

	for _, x := range []int{1, 2} {
		if b, _, r := testSnapshotPixel(t, server, win, x, 1); b != 0xff || r != 0 {
			t.Fatalf("pixel (%d,1) inside depth-1 CPClipMask = b%d r%d, want blue", x, b, r)
		}
	}
	for _, x := range []int{0, 3, 4} {
		if b, _, r := testSnapshotPixel(t, server, win, x, 1); r != 0xff || b != 0 {
			t.Fatalf("pixel (%d,1) outside depth-1 CPClipMask = b%d r%d, want red", x, b, r)
		}
	}

	// Moving CPClipXOrigin after FreePixmap translates the retained clip.
	p = nil
	put32(&p, dstPic)
	put32(&p, 1<<4)
	put32(&p, 4)
	c.send(renderMajor, 5, p)
	fillPic(0, 0xffff, 0)
	c.sync()
	for _, x := range []int{4, 5} {
		if _, g, r := testSnapshotPixel(t, server, win, x, 1); g != 0xff || r != 0 {
			t.Fatalf("pixel (%d,1) inside shifted retained clip = g%d r%d, want green", x, g, r)
		}
	}
	if _, g, r := testSnapshotPixel(t, server, win, 3, 1); r != 0xff || g != 0 {
		t.Fatalf("pixel (3,1) outside shifted retained clip = g%d r%d, want red", g, r)
	}

	// An all-zero depth-1 pixmap clips everything out even after FreePixmap.
	emptyMask := c.base | 5
	p = nil
	put32(&p, emptyMask)
	put32(&p, win)
	put16(&p, 4)
	put16(&p, 4)
	c.send(opCreatePixmap, 1, p)
	p = nil
	put32(&p, dstPic)
	put32(&p, 1<<6)
	put32(&p, emptyMask)
	c.send(renderMajor, 5, p)
	p = nil
	put32(&p, emptyMask)
	c.send(opFreePixmap, 0, p)
	fillPic(0xffff, 0xffff, 0)
	c.sync()
	if _, g, r := testSnapshotPixel(t, server, win, 4, 1); g != 0xff || r != 0 {
		t.Fatalf("empty retained clip overwrote pixel (4,1): g%d r%d, want green", g, r)
	}

	// Invalid CPClipMask IDs are rejected with BadPixmap / BadMatch.
	p = nil
	put32(&p, dstPic)
	put32(&p, 1<<6)
	put32(&p, c.base|99)
	c.send(renderMajor, 5, p)
	if head := c.read(32); head[0] != 0 || head[1] != errBadPixmap {
		t.Fatalf("missing CPClipMask = type %d code %d, want BadPixmap", head[0], head[1])
	}
	colorPix := c.base | 6
	p = nil
	put32(&p, colorPix)
	put32(&p, win)
	put16(&p, 4)
	put16(&p, 4)
	c.send(opCreatePixmap, 24, p)
	p = nil
	put32(&p, dstPic)
	put32(&p, 1<<6)
	put32(&p, colorPix)
	c.send(renderMajor, 5, p)
	if head := c.read(32); head[0] != 0 || head[1] != errBadMatch {
		t.Fatalf("depth-24 CPClipMask = type %d code %d, want BadMatch", head[0], head[1])
	}

	// An erroring ChangePicture (e.g. valid CPRepeat/CPClipXOrigin combined with
	// an invalid CPClipMask) must not partially mutate the picture.
	server.mu.Lock()
	beforePic := *server.pictures[dstPic]
	beforeClips := append([]rect(nil), beforePic.clipRects...)
	server.mu.Unlock()
	p = nil
	put32(&p, dstPic)
	put32(&p, (1<<0)|(1<<4)|(1<<6))
	put32(&p, 1) // CPRepeat = Normal
	put32(&p, 9) // CPClipXOrigin = 9
	put32(&p, c.base|99)
	c.send(renderMajor, 5, p)
	if head := c.read(32); head[0] != 0 || head[1] != errBadPixmap {
		t.Fatalf("missing CPClipMask with other values = type %d code %d, want BadPixmap", head[0], head[1])
	}
	server.mu.Lock()
	afterPic := *server.pictures[dstPic]
	server.mu.Unlock()
	if afterPic.repeat != beforePic.repeat || afterPic.clipX != beforePic.clipX || afterPic.useClipRects != beforePic.useClipRects || len(afterPic.clipRects) != len(beforeClips) {
		t.Fatalf("failing ChangePicture partially mutated picture: got repeat=%d clipX=%d useClip=%v len=%d; want repeat=%d clipX=%d useClip=%v len=%d",
			afterPic.repeat, afterPic.clipX, afterPic.useClipRects, len(afterPic.clipRects),
			beforePic.repeat, beforePic.clipX, beforePic.useClipRects, len(beforeClips))
	}

	// Clearing CPClipMask=None restores unclipped drawing.
	p = nil
	put32(&p, dstPic)
	put32(&p, 1<<6)
	put32(&p, 0)
	c.send(renderMajor, 5, p)
	fillPic(0, 0xffff, 0)
	c.sync()
	for _, x := range []int{0, 3, 7} {
		if _, g, r := testSnapshotPixel(t, server, win, x, 1); g != 0xff || r != 0 {
			t.Fatalf("pixel (%d,1) after CPClipMask=None = g%d r%d, want green", x, g, r)
		}
	}
}

func TestCopyAreaAndCopyPlaneSendNoExposeWhenEnabled(t *testing.T) {
	server, c := startTestServer(t)
	win := c.base | 1
	srcPix := c.base | 2
	bmPix := c.base | 3
	gc := c.base | 4
	c.createTestWindow(win, 0, 0, 16, 16, 0, 0)
	c.mapTestWindow(win)
	var p []byte
	put32(&p, srcPix)
	put32(&p, win)
	put16(&p, 8)
	put16(&p, 8)
	c.send(opCreatePixmap, 24, p)
	p = nil
	put32(&p, bmPix)
	put32(&p, win)
	put16(&p, 8)
	put16(&p, 8)
	c.send(opCreatePixmap, 1, p)
	c.createGC(gc, win)

	copyArea := func(src, dst uint32, w, h uint16) [][]byte {
		var payload []byte
		put32(&payload, src)
		put32(&payload, dst)
		put32(&payload, gc)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, w)
		put16(&payload, h)
		c.send(opCopyArea, 0, payload)
		return c.syncSkippingEvents()
	}
	copyPlane := func(src, dst uint32) [][]byte {
		var payload []byte
		put32(&payload, src)
		put32(&payload, dst)
		put32(&payload, gc)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 0)
		put16(&payload, 4)
		put16(&payload, 4)
		put32(&payload, 1)
		c.send(opCopyPlane, 0, payload)
		return c.syncSkippingEvents()
	}

	// X11 CreateGC defaults graphics-exposures to True (libX11 elides
	// GCGraphicsExposures=True on the wire), so a fresh GC emits NoExpose.
	checkNoExpose := func(name string, evs [][]byte, wantDst uint32, wantMajor byte) {
		t.Helper()
		if len(evs) != 1 {
			t.Fatalf("%s emitted %d NoExpose events, want 1", name, len(evs))
		}
		ev := evs[0]
		if gotDst := binary.LittleEndian.Uint32(ev[4:]); gotDst != wantDst {
			t.Fatalf("%s NoExpose drawable = %#x, want %#x", name, gotDst, wantDst)
		}
		if gotMinor := binary.LittleEndian.Uint16(ev[8:]); gotMinor != 0 {
			t.Fatalf("%s NoExpose minor = %d, want 0", name, gotMinor)
		}
		if ev[10] != wantMajor {
			t.Fatalf("%s NoExpose major = %d, want %d", name, ev[10], wantMajor)
		}
	}
	checkNoExpose("default GC CopyArea", filterEvents(copyArea(srcPix, win, 4, 4), evNoExpose), win, opCopyArea)

	// graphicsExposures=false sends no NoExpose events.
	c.changeGC(gc, gcGraphicsExposures, 0)
	if evs := filterEvents(copyArea(srcPix, win, 4, 4), evNoExpose); len(evs) != 0 {
		t.Fatalf("CopyArea with graphicsExposures=false emitted %d NoExpose events, want 0", len(evs))
	}
	if evs := filterEvents(copyPlane(bmPix, win), evNoExpose); len(evs) != 0 {
		t.Fatalf("CopyPlane with graphicsExposures=false emitted %d NoExpose events, want 0", len(evs))
	}

	c.changeGC(gc, gcGraphicsExposures, 1)
	checkNoExpose("CopyArea(pixmap->window)", filterEvents(copyArea(srcPix, win, 4, 4), evNoExpose), win, opCopyArea)
	checkNoExpose("CopyArea(window->pixmap)", filterEvents(copyArea(win, srcPix, 4, 4), evNoExpose), srcPix, opCopyArea)
	checkNoExpose("CopyArea(zero-size)", filterEvents(copyArea(srcPix, win, 0, 0), evNoExpose), win, opCopyArea)
	checkNoExpose("CopyPlane(bitmap->window)", filterEvents(copyPlane(bmPix, win), evNoExpose), win, opCopyPlane)

	// Cross-client CopyArea delivers NoExpose to the requesting client, not the source window owner.
	c2 := connectTestClient(t, server)
	win2 := c2.base | 1
	gc2 := c2.base | 2
	c2.createTestWindow(win2, 0, 0, 8, 8, 0, 0)
	c2.mapTestWindow(win2)
	c2.createGC(gc2, win2)
	c2.changeGC(gc2, gcGraphicsExposures, 1)
	p = nil
	put32(&p, win)
	put32(&p, win2)
	put32(&p, gc2)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 4)
	put16(&p, 4)
	c2.send(opCopyArea, 0, p)
	checkNoExpose("cross-client CopyArea", filterEvents(c2.syncSkippingEvents(), evNoExpose), win2, opCopyArea)
	if evs := filterEvents(c.syncSkippingEvents(), evNoExpose); len(evs) != 0 {
		t.Fatalf("source owner received %d NoExpose events for another client's CopyArea, want 0", len(evs))
	}

	// Source extending past the 8x8 pixmap emits GraphicsExposure for the
	// missing destination regions and no NoExpose.
	copyAreaRect := func(src, dst uint32, sx, sy, dx, dy int16, w, h uint16) [][]byte {
		var payload []byte
		put32(&payload, src)
		put32(&payload, dst)
		put32(&payload, gc)
		put16(&payload, uint16(sx))
		put16(&payload, uint16(sy))
		put16(&payload, uint16(dx))
		put16(&payload, uint16(dy))
		put16(&payload, w)
		put16(&payload, h)
		c.send(opCopyArea, 0, payload)
		return c.syncSkippingEvents()
	}
	evs := copyAreaRect(srcPix, win, 0, 0, 2, 3, 10, 10)
	if noExp := filterEvents(evs, evNoExpose); len(noExp) != 0 {
		t.Fatalf("out-of-bounds CopyArea emitted %d NoExpose events, want 0", len(noExp))
	}
	gExp := filterEvents(evs, evGraphicsExpose)
	if len(gExp) != 2 {
		t.Fatalf("out-of-bounds CopyArea emitted %d GraphicsExposure events, want 2", len(gExp))
	}
	wantRects := [][4]int{{2, 11, 10, 2}, {10, 3, 2, 8}}
	for i, ev := range gExp {
		if gotDst := binary.LittleEndian.Uint32(ev[4:]); gotDst != win {
			t.Fatalf("GraphicsExposure[%d] drawable = %#x, want %#x", i, gotDst, win)
		}
		got := [4]int{
			int(binary.LittleEndian.Uint16(ev[8:])),
			int(binary.LittleEndian.Uint16(ev[10:])),
			int(binary.LittleEndian.Uint16(ev[12:])),
			int(binary.LittleEndian.Uint16(ev[14:])),
		}
		if got != wantRects[i] {
			t.Fatalf("GraphicsExposure[%d] rect = %v, want %v", i, got, wantRects[i])
		}
		if minor := binary.LittleEndian.Uint16(ev[16:]); minor != 0 {
			t.Fatalf("GraphicsExposure[%d] minor = %d, want 0", i, minor)
		}
		if count := int(binary.LittleEndian.Uint16(ev[18:])); count != len(gExp)-1-i {
			t.Fatalf("GraphicsExposure[%d] count = %d, want %d", i, count, len(gExp)-1-i)
		}
		if ev[20] != opCopyArea {
			t.Fatalf("GraphicsExposure[%d] major = %d, want %d", i, ev[20], opCopyArea)
		}
	}

	// Negative source origin also emits GraphicsExposure for the missing top/left strips.
	evs = copyAreaRect(srcPix, win, -2, -1, 0, 0, 4, 4)
	if noExp := filterEvents(evs, evNoExpose); len(noExp) != 0 {
		t.Fatalf("negative-origin CopyArea emitted %d NoExpose events, want 0", len(noExp))
	}
	if gExp = filterEvents(evs, evGraphicsExpose); len(gExp) == 0 {
		t.Fatal("negative-origin CopyArea emitted 0 GraphicsExposure events, want >0")
	}

	// Out-of-bounds CopyArea clipped to an in-bounds GC region emits NoExpose
	// instead of GraphicsExposure for pixels the client clipped out.
	p = nil
	put32(&p, gc)
	put16(&p, 0)
	put16(&p, 0)
	put16(&p, 2)
	put16(&p, 3)
	put16(&p, 8)
	put16(&p, 8)
	c.send(opSetClipRectangles, 0, p)
	evs = copyAreaRect(srcPix, win, 0, 0, 2, 3, 10, 10)
	if gExp = filterEvents(evs, evGraphicsExpose); len(gExp) != 0 {
		t.Fatalf("clipped out-of-bounds CopyArea emitted %d GraphicsExposure events, want 0", len(gExp))
	}
	checkNoExpose("clipped out-of-bounds CopyArea", filterEvents(evs, evNoExpose), win, opCopyArea)
	c.changeGC(gc, gcClipMask, 0)

	// With graphicsExposures=false, out-of-bounds CopyArea emits neither event.
	c.changeGC(gc, gcGraphicsExposures, 0)
	evs = copyAreaRect(srcPix, win, 0, 0, 2, 3, 10, 10)
	if len(filterEvents(evs, evGraphicsExpose, evNoExpose)) != 0 {
		t.Fatalf("out-of-bounds CopyArea with graphicsExposures=false emitted events: %v", evs)
	}

	// Out-of-bounds source pixels must never copy synthetic zero into dst:
	// - Window WITH a background (red) fills missing destination regions with its background.
	// - Window WITHOUT a background preserves existing destination pixels (blue).
	// - Pixmap destination preserves existing destination pixels (blue).
	c.changeGC(gc, gcGraphicsExposures, 1)
	fillRect := func(drawable uint32, color uint32, x, y, w, h uint16) {
		c.changeGC(gc, gcForeground, color)
		var rp []byte
		put32(&rp, drawable)
		put32(&rp, gc)
		put16(&rp, x)
		put16(&rp, y)
		put16(&rp, w)
		put16(&rp, h)
		c.send(opPolyFillRectangle, 0, rp)
	}
	fillRect(srcPix, 0x00ff00, 0, 0, 8, 8) // green source

	bgWin := c.base | 10
	c.createTestWindow(bgWin, 0, 0, 16, 16, 0, 0xff0000) // red background
	c.mapTestWindow(bgWin)
	fillRect(bgWin, 0x0000ff, 0, 0, 16, 16) // paint blue over background
	evs = copyAreaRect(srcPix, bgWin, 0, 0, 2, 3, 10, 10)
	if len(filterEvents(evs, evGraphicsExpose)) == 0 {
		t.Fatal("out-of-bounds CopyArea to window with background emitted no GraphicsExposure")
	}
	if b, g, r := testSnapshotPixel(t, server, bgWin, 4, 5); g != 0xff || r != 0 || b != 0 {
		t.Fatalf("copied pixel in bgWin = rgb(%d,%d,%d), want green", r, g, b)
	}
	if b, g, r := testSnapshotPixel(t, server, bgWin, 11, 5); r != 0xff || g != 0 || b != 0 {
		t.Fatalf("missing strip pixel in bgWin = rgb(%d,%d,%d), want red window background", r, g, b)
	}

	noBgWin := c.base | 11
	var cp []byte
	put32(&cp, noBgWin)
	put32(&cp, rootWindowID)
	put16(&cp, 0)
	put16(&cp, 0)
	put16(&cp, 16)
	put16(&cp, 16)
	put16(&cp, 0)
	put16(&cp, 1)
	put32(&cp, 0)
	put32(&cp, 0) // no cwBackPixel, no cwBackPixmap -> None
	c.send(opCreateWindow, 0, cp)
	c.mapTestWindow(noBgWin)
	fillRect(noBgWin, 0x0000ff, 0, 0, 16, 16)
	evs = copyAreaRect(srcPix, noBgWin, 0, 0, 2, 3, 10, 10)
	if len(filterEvents(evs, evGraphicsExpose)) == 0 {
		t.Fatal("out-of-bounds CopyArea to window without background emitted no GraphicsExposure")
	}
	if b, g, r := testSnapshotPixel(t, server, noBgWin, 11, 5); b != 0xff || r != 0 || g != 0 {
		t.Fatalf("missing strip pixel in noBgWin = rgb(%d,%d,%d), want preserved blue", r, g, b)
	}

	dstPix := c.base | 12
	p = nil
	put32(&p, dstPix)
	put32(&p, win)
	put16(&p, 16)
	put16(&p, 16)
	c.send(opCreatePixmap, 24, p)
	fillRect(dstPix, 0x0000ff, 0, 0, 16, 16)
	evs = copyAreaRect(srcPix, dstPix, 0, 0, 2, 3, 10, 10)
	if len(filterEvents(evs, evGraphicsExpose)) == 0 {
		t.Fatal("out-of-bounds CopyArea to pixmap emitted no GraphicsExposure")
	}
	server.mu.Lock()
	pixVal := server.pixmaps[dstPix].surf.at(11, 5)
	copiedVal := server.pixmaps[dstPix].surf.at(4, 5)
	server.mu.Unlock()
	if pixVal&0xffffff != 0x0000ff {
		t.Fatalf("missing strip pixel in dstPix = %#08x, want preserved blue", pixVal)
	}
	if copiedVal&0xffffff != 0x00ff00 {
		t.Fatalf("copied pixel in dstPix = %#08x, want green", copiedVal)
	}

	// ParentRelative child whose parent has NO defined background (even with red
	// drawn onto the parent's surface) resolves to None and preserves blue.
	createChild := func(id, parent uint32, mask, value uint32) {
		var p []byte
		put32(&p, id)
		put32(&p, parent)
		put16(&p, 0)
		put16(&p, 0)
		put16(&p, 16)
		put16(&p, 16)
		put16(&p, 0)
		put16(&p, 1)
		put32(&p, 0)
		put32(&p, mask)
		if mask != 0 {
			put32(&p, value)
		}
		c.send(opCreateWindow, 0, p)
	}
	noBgParent := c.base | 13
	createChild(noBgParent, rootWindowID, 0, 0)
	c.mapTestWindow(noBgParent)
	fillRect(noBgParent, 0xff0000, 0, 0, 16, 16) // red drawn content, NOT background
	prNoBgChild := c.base | 14
	createChild(prNoBgChild, noBgParent, cwBackPixmap, 1) // ParentRelative
	c.mapTestWindow(prNoBgChild)
	fillRect(prNoBgChild, 0x0000ff, 0, 0, 16, 16)
	evs = copyAreaRect(srcPix, prNoBgChild, 0, 0, 2, 3, 10, 10)
	if len(filterEvents(evs, evGraphicsExpose)) == 0 {
		t.Fatal("out-of-bounds CopyArea to ParentRelative(None) child emitted no GraphicsExposure")
	}
	server.mu.Lock()
	prNoBgPix := server.windows[prNoBgChild].surf.at(11, 5)
	server.mu.Unlock()
	if prNoBgPix&0xffffff != 0x0000ff {
		t.Fatalf("missing strip pixel in ParentRelative(None) child = %#08x, want preserved blue", prNoBgPix)
	}

	// Multi-level ParentRelative resolves up the ancestor chain to the nearest
	// defined background (yellow on grandparent).
	gp := c.base | 15
	createChild(gp, rootWindowID, cwBackPixel, 0xffff00)
	c.mapTestWindow(gp)
	prParent := c.base | 16
	createChild(prParent, gp, cwBackPixmap, 1)
	c.mapTestWindow(prParent)
	prChild := c.base | 17
	createChild(prChild, prParent, cwBackPixmap, 1)
	c.mapTestWindow(prChild)
	fillRect(prChild, 0x0000ff, 0, 0, 16, 16)
	evs = copyAreaRect(srcPix, prChild, 0, 0, 2, 3, 10, 10)
	if len(filterEvents(evs, evGraphicsExpose)) == 0 {
		t.Fatal("out-of-bounds CopyArea to multi-level ParentRelative child emitted no GraphicsExposure")
	}
	server.mu.Lock()
	prChildPix := server.windows[prChild].surf.at(11, 5)
	server.mu.Unlock()
	if prChildPix&0xffffff != 0xffff00 {
		t.Fatalf("missing strip pixel in multi-level ParentRelative child = %#08x, want yellow ancestor background", prChildPix)
	}
}
