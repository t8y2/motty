package x11

import (
	"testing"
	"time"
)

// holdCommits stops the commit loop from flushing frames until
// releaseCommits is called, so a test can send a burst of requests
// deterministically without relying on wall-clock timing.
func holdCommits(server *Server) {
	server.mu.Lock()
	server.commitQuiet = time.Hour
	server.commitMaxDelay = time.Hour
	server.mu.Unlock()
}

func releaseCommits(server *Server) {
	server.mu.Lock()
	server.commitQuiet, server.commitMaxDelay = 0, 0
	server.wakeCommitterLocked()
	server.mu.Unlock()
}

func (c *testClient) polyFillRect(window, gc uint32, x, y, w, h uint16) {
	var payload []byte
	put32(&payload, window)
	put32(&payload, gc)
	put16(&payload, x)
	put16(&payload, y)
	put16(&payload, w)
	put16(&payload, h)
	c.send(opPolyFillRectangle, 0, payload)
}

func presentedRGB(t *testing.T, p *testPresenter, x, y int) (byte, byte, byte) {
	t.Helper()
	if x < 0 || y < 0 || x >= p.w || y >= p.h {
		t.Fatalf("pixel %d,%d outside %dx%d presentation", x, y, p.w, p.h)
	}
	off := (y*p.w + x) * 4
	return p.pix[off+2], p.pix[off+1], p.pix[off]
}

func TestMappedEventCarriesFirstCommittedFrame(t *testing.T) {
	server, c, log := startNotifyTestServer(t)
	holdCommits(server)

	id := c.base | 1
	gc := c.base | 2
	c.createTestWindow(id, 0, 0, 40, 30, 0, 0x0000ff)
	c.createGC(gc, id)
	c.mapTestWindow(id)
	c.changeGC(gc, gcForeground, 0x00ff00)
	c.polyFillRect(id, gc, 10, 10, 10, 10)
	c.sync()

	for _, e := range log.snapshot() {
		if e.Kind == EventMapped && e.Window == id {
			t.Fatalf("EventMapped emitted before the first frame committed: %+v", e)
		}
	}
	var surface testPresenter
	if _, ok := server.PresentWindow(id, &surface, nil); ok {
		t.Fatal("PresentWindow delivered a frame before commit")
	}

	releaseCommits(server)
	log.waitFor(t, Event{Kind: EventMapped, Window: id})
	if _, ok := server.PresentWindow(id, &surface, nil); !ok {
		t.Fatal("PresentWindow delivered no first frame")
	}
	if r, g, b := presentedRGB(t, &surface, 12, 12); r != 0 || g != 255 || b != 0 {
		t.Fatalf("filled pixel = rgb(%d,%d,%d), want green", r, g, b)
	}
	if r, g, b := presentedRGB(t, &surface, 0, 0); r != 0 || g != 0 || b != 255 {
		t.Fatalf("background pixel = rgb(%d,%d,%d), want blue", r, g, b)
	}
}

func TestDrawBurstCommitsAsOneFrame(t *testing.T) {
	server, c, log := startNotifyTestServer(t)
	holdCommits(server)

	id := c.base | 1
	gc := c.base | 2
	c.createTestWindow(id, 0, 0, 120, 100, 0, 0x000000)
	c.createGC(gc, id)
	c.mapTestWindow(id)
	c.sync()
	releaseCommits(server)
	log.waitFor(t, Event{Kind: EventMapped, Window: id})
	var surface testPresenter
	if _, ok := server.PresentWindow(id, &surface, nil); !ok {
		t.Fatal("missing initial frame")
	}

	// Send the separate requests of one repaint burst: 20 scattered fills
	// cannot be represented in fewer than eight coalesced rectangles.
	holdCommits(server)
	c.changeGC(gc, gcForeground, 0x00ff00)
	for row := 0; row < 4; row++ {
		for col := 0; col < 5; col++ {
			c.polyFillRect(id, gc, uint16(8+col*22), uint16(8+row*22), 4, 4)
		}
	}
	c.sync()

	for _, e := range log.snapshot() {
		if e.Kind == EventUpdated && e.Window == id {
			t.Fatalf("EventUpdated emitted before burst commit: %+v", e)
		}
	}
	if _, ok := server.PresentWindow(id, &surface, nil); ok {
		t.Fatal("presenter observed an intermediate frame during the burst")
	}

	releaseCommits(server)
	log.waitFor(t, Event{Kind: EventUpdated, Window: id})
	surface.updates = 0
	updates := 0
	for _, e := range log.snapshot() {
		if e.Kind == EventUpdated && e.Window == id {
			updates++
		}
	}
	if updates != 1 {
		t.Fatalf("EventUpdated count = %d, want one commit for the burst", updates)
	}
	if _, ok := server.PresentWindow(id, &surface, nil); !ok {
		t.Fatal("missing committed frame")
	}
	if surface.updates == 0 || surface.updates > maxDirtyRects {
		t.Fatalf("Update calls = %d, want 1..%d coalesced rectangles", surface.updates, maxDirtyRects)
	}
	for row := 0; row < 4; row++ {
		for col := 0; col < 5; col++ {
			x, y := 10+col*22, 10+row*22
			if r, g, b := presentedRGB(t, &surface, x, y); r != 0 || g != 255 || b != 0 {
				t.Fatalf("fill at (%d,%d) = rgb(%d,%d,%d), want green", x, y, r, g, b)
			}
		}
	}
	if r, g, b := presentedRGB(t, &surface, 2, 2); r != 0 || g != 0 || b != 0 {
		t.Fatalf("background pixel = rgb(%d,%d,%d), want black", r, g, b)
	}
}

func TestUnmapBeforeFirstCommitEmitsNoLifecycle(t *testing.T) {
	server, c, log := startNotifyTestServer(t)
	holdCommits(server)

	early := c.base | 1
	other := c.base | 2
	c.createTestWindow(early, 0, 0, 30, 30, 0, 0)
	c.mapTestWindow(early)
	c.unmapTestWindow(early)
	c.createTestWindow(other, 0, 0, 30, 30, 0, 0)
	c.mapTestWindow(other)
	c.sync()
	releaseCommits(server)
	log.waitFor(t, Event{Kind: EventMapped, Window: other})

	for _, e := range log.snapshot() {
		if e.Window == early {
			t.Fatalf("unmapped-before-present window emitted %+v", e)
		}
	}
}

func TestInputOnlyTopLevelDoesNotOpenNativeWindow(t *testing.T) {
	server, c, log := startNotifyTestServer(t)
	holdCommits(server)

	const (
		grabWin   = 1
		plainWin  = 2
		visibleIO = 3
	)
	createInputOnly := func(id uint32, x, y int, override bool) {
		var payload []byte
		put32(&payload, id)
		put32(&payload, rootWindowID)
		put16(&payload, uint16(int16(x)))
		put16(&payload, uint16(int16(y)))
		put16(&payload, 10)
		put16(&payload, 10)
		put16(&payload, 0)
		put16(&payload, 2) // InputOnly
		put32(&payload, 0)
		if override {
			put32(&payload, cwOverrideRedirect)
			put32(&payload, 1)
		} else {
			put32(&payload, 0)
		}
		c.send(opCreateWindow, 0, payload)
	}

	grabID := c.base | grabWin
	plainID := c.base | plainWin
	ioID := c.base | visibleIO
	createInputOnly(grabID, -100, -100, true)
	createInputOnly(plainID, 20, 20, false)
	c.mapTestWindow(grabID)
	c.mapTestWindow(plainID)
	c.createTestWindow(ioID, 0, 0, 40, 30, 0, 0x00ff00)
	c.mapTestWindow(ioID)
	c.sync()

	releaseCommits(server)
	log.waitFor(t, Event{Kind: EventMapped, Window: ioID})

	if _, ok := server.WindowInfo(grabID); ok {
		t.Fatalf("WindowInfo reported InputOnly grab window %#x", grabID)
	}
	if _, ok := server.WindowInfo(plainID); ok {
		t.Fatalf("WindowInfo reported InputOnly window %#x", plainID)
	}
	// Focus, unmap, and destroy must still succeed without presenter events.
	c.send(opSetInputFocus, 1, littleEndianWords(grabID, 0))
	c.unmapTestWindow(grabID)
	c.destroyTestWindow(grabID)
	c.unmapTestWindow(plainID)
	c.destroyTestWindow(plainID)
	c.sync()

	for _, e := range log.snapshot() {
		if e.Window == grabID || e.Window == plainID {
			t.Fatalf("InputOnly top-level emitted presenter event %+v", e)
		}
	}
}
