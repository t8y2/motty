package x11

import "testing"

// With repeat none, a source picture outside its bounds is transparent black;
// pictOpSrc clears those destination pixels instead of leaving them untouched.
func TestCompositeDirectSrcClearsOutsideSource(t *testing.T) {
	server, c := startTestServer(t)
	dstWin := c.base | 1
	srcWin := c.base | 2
	dstPic := c.base | 3
	srcPic := c.base | 4
	c.createTestWindow(dstWin, 0, 0, 5, 1, 0, 0x00ff00)
	c.createTestWindow(srcWin, 0, 0, 2, 1, 0, 0xff0000)
	c.mapTestWindow(dstWin)
	c.mapTestWindow(srcWin)
	c.sync()

	var payload []byte
	put32(&payload, dstPic)
	put32(&payload, dstWin)
	put32(&payload, formatRGB24)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload) // CreatePicture dst
	payload = nil
	put32(&payload, srcPic)
	put32(&payload, srcWin)
	put32(&payload, formatARGB32)
	put32(&payload, 0)
	c.send(renderMajor, 4, payload) // CreatePicture src

	payload = nil
	payload = append(payload, pictOpSrc, 0, 0, 0)
	put32(&payload, srcPic)
	put32(&payload, 0) // mask
	put32(&payload, dstPic)
	put16(&payload, 0xffff)         // xSrc = -1
	put16(&payload, 0)              // ySrc
	put16(&payload, 0)              // xMask
	put16(&payload, 0)              // yMask
	put16(&payload, 0)              // xDst
	put16(&payload, 0)              // yDst
	put16(&payload, 4)              // width
	put16(&payload, 1)              // height
	c.send(renderMajor, 8, payload) // Composite
	c.sync()

	for x, want := range map[int][3]byte{
		0: {0, 0, 0},   // left of the source
		1: {255, 0, 0}, // copied red
		2: {255, 0, 0}, // copied red
		3: {0, 0, 0},   // right of the source
		4: {0, 255, 0}, // outside the composite destination region
	} {
		b, g, r := testSnapshotPixel(t, server, dstWin, x, 0)
		if r != want[0] || g != want[1] || b != want[2] {
			t.Fatalf("dst pixel %d = rgb(%d,%d,%d), want rgb(%d,%d,%d)", x, r, g, b, want[0], want[1], want[2])
		}
	}
}
