package spice

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func buildSpiceCursor(flags uint16, unique uint64, typ uint8, width, height, hotX, hotY uint16, data []byte) []byte {
	var buf []byte
	put16 := func(v uint16) {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], v)
		buf = append(buf, b[:]...)
	}
	put64 := func(v uint64) {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], v)
		buf = append(buf, b[:]...)
	}
	put16(flags)
	if flags&cursorFlagNone != 0 {
		return buf
	}
	put64(unique)
	buf = append(buf, typ)
	put16(width)
	put16(height)
	put16(hotX)
	put16(hotY)
	buf = append(buf, data...)
	return buf
}

func buildCursorInitMsg(x, y int16, trailLen, trailFreq uint16, visible byte, cursor []byte) []byte {
	var buf [9]byte
	binary.LittleEndian.PutUint16(buf[0:2], uint16(x))
	binary.LittleEndian.PutUint16(buf[2:4], uint16(y))
	binary.LittleEndian.PutUint16(buf[4:6], trailLen)
	binary.LittleEndian.PutUint16(buf[6:8], trailFreq)
	buf[8] = visible
	return append(buf[:], cursor...)
}

func buildCursorSetMsg(x, y int16, visible byte, cursor []byte) []byte {
	var buf [5]byte
	binary.LittleEndian.PutUint16(buf[0:2], uint16(x))
	binary.LittleEndian.PutUint16(buf[2:4], uint16(y))
	buf[4] = visible
	return append(buf[:], cursor...)
}

func newTestCursorState(notified *int) *cursorState {
	client := &Client{
		opts: Options{
			Notify: func() {
				if notified != nil {
					*notified++
				}
			},
		},
	}
	return newCursorState(client, nil)
}

func TestCursorInitAndSetRespectVisibleFlag(t *testing.T) {
	pixels := []byte{
		0x11, 0x22, 0x33, 0xff, 0x44, 0x55, 0x66, 0x80,
		0x77, 0x88, 0x99, 0xff, 0xaa, 0xbb, 0xcc, 0x40,
	}

	t.Run("CURSOR_INIT hidden with shape hides pointer but caches shape", func(t *testing.T) {
		var notified int
		cs := newTestCursorState(&notified)

		initCur := buildSpiceCursor(cursorFlagCacheMe, 101, cursorTypeAlpha, 2, 2, 1, 1, pixels)
		if err := cs.handle(msgCursorInit, buildCursorInitMsg(10, 20, 0, 0, 0, initCur)); err != nil {
			t.Fatalf("handle CURSOR_INIT: %v", err)
		}
		kind, shape, v1 := cs.pointer()
		if kind != PointerHidden {
			t.Fatalf("after hidden CURSOR_INIT: kind = %v, want PointerHidden", kind)
		}
		if shape.Width != 0 || shape.Height != 0 || len(shape.BGRA) != 0 {
			t.Fatalf("after hidden CURSOR_INIT: unexpected shape %+v", shape)
		}
		if notified == 0 {
			t.Fatalf("expected notification on hidden CURSOR_INIT")
		}

		// A later visible CURSOR_SET referencing the cached shape must show it.
		fromCache := buildSpiceCursor(cursorFlagFromCache, 101, 0, 0, 0, 0, 0, nil)
		if err := cs.handle(msgCursorSet, buildCursorSetMsg(12, 24, 1, fromCache)); err != nil {
			t.Fatalf("handle CURSOR_SET FROM_CACHE: %v", err)
		}
		kind, shape, v2 := cs.pointer()
		if kind != PointerBitmap {
			t.Fatalf("after visible FROM_CACHE: kind = %v, want PointerBitmap", kind)
		}
		if v2 <= v1 {
			t.Fatalf("version did not advance: v1=%d v2=%d", v1, v2)
		}
		if shape.Width != 2 || shape.Height != 2 || shape.HotX != 1 || shape.HotY != 1 {
			t.Fatalf("shape geometry = %dx%d hot (%d,%d), want 2x2 hot (1,1)",
				shape.Width, shape.Height, shape.HotX, shape.HotY)
		}
		if !bytes.Equal(shape.BGRA, pixels) {
			t.Fatalf("shape pixels = %x, want %x", shape.BGRA, pixels)
		}
	})

	t.Run("CURSOR_SET hidden with shape hides active bitmap pointer and caches shape", func(t *testing.T) {
		var notified int
		cs := newTestCursorState(&notified)

		visibleCur := buildSpiceCursor(0, 1, cursorTypeAlpha, 2, 2, 0, 0, pixels)
		if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, visibleCur)); err != nil {
			t.Fatalf("handle visible CURSOR_SET: %v", err)
		}
		kind, _, v1 := cs.pointer()
		if kind != PointerBitmap {
			t.Fatalf("after visible CURSOR_SET: kind = %v, want PointerBitmap", kind)
		}

		hiddenPixels := []byte{0x01, 0x02, 0x03, 0xff}
		hiddenCur := buildSpiceCursor(cursorFlagCacheMe, 202, cursorTypeAlpha, 1, 1, 1, 0, hiddenPixels)
		if err := cs.handle(msgCursorSet, buildCursorSetMsg(5, 6, 0, hiddenCur)); err != nil {
			t.Fatalf("handle hidden CURSOR_SET: %v", err)
		}
		kind, shape, v2 := cs.pointer()
		if kind != PointerHidden {
			t.Fatalf("after hidden CURSOR_SET: kind = %v, want PointerHidden", kind)
		}
		if shape.Width != 0 || shape.Height != 0 {
			t.Fatalf("after hidden CURSOR_SET: shape = %+v, want empty", shape)
		}
		if v2 <= v1 {
			t.Fatalf("version did not advance on hidden CURSOR_SET: v1=%d v2=%d", v1, v2)
		}

		// Confirm the hidden CURSOR_SET still populated the cache.
		fromCache := buildSpiceCursor(cursorFlagFromCache, 202, 0, 0, 0, 0, 0, nil)
		if err := cs.handle(msgCursorSet, buildCursorSetMsg(5, 6, 1, fromCache)); err != nil {
			t.Fatalf("handle CURSOR_SET FROM_CACHE: %v", err)
		}
		kind, shape, _ = cs.pointer()
		if kind != PointerBitmap || !bytes.Equal(shape.BGRA, hiddenPixels) || shape.HotX != 1 || shape.HotY != 0 {
			t.Fatalf("cached hidden shape mismatch: kind=%v shape=%+v", kind, shape)
		}
	})
}

func TestCursorFromCacheZeroDimensionsAndHotspotPreserved(t *testing.T) {
	pixels := make([]byte, 3*2*4)
	for i := range pixels {
		pixels[i] = byte(i + 1)
	}

	cases := []struct {
		name             string
		hdrW, hdrH       uint16
		hdrHotX, hdrHotY uint16
	}{
		{name: "zeroed cache header", hdrW: 0, hdrH: 0, hdrHotX: 0, hdrHotY: 0},
		{name: "non-zero dimensions with zeroed hotspot", hdrW: 3, hdrH: 2, hdrHotX: 0, hdrHotY: 0},
		{name: "different header hotspot does not clobber cached hotspot", hdrW: 3, hdrH: 2, hdrHotX: 1, hdrHotY: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cs := newTestCursorState(nil)
			cacheCur := buildSpiceCursor(cursorFlagCacheMe, 42, cursorTypeAlpha, 3, 2, 2, 1, pixels)
			if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, cacheCur)); err != nil {
				t.Fatalf("handle CACHE_ME: %v", err)
			}
			// Hide first so the FROM_CACHE must actively restore PointerBitmap.
			if err := cs.handle(msgCursorHide, nil); err != nil {
				t.Fatalf("handle HIDE: %v", err)
			}

			refCur := buildSpiceCursor(cursorFlagFromCache, 42, 0, tc.hdrW, tc.hdrH, tc.hdrHotX, tc.hdrHotY, nil)
			if err := cs.handle(msgCursorSet, buildCursorSetMsg(1, 2, 1, refCur)); err != nil {
				t.Fatalf("handle FROM_CACHE: %v", err)
			}
			kind, shape, _ := cs.pointer()
			if kind != PointerBitmap {
				t.Fatalf("kind = %v, want PointerBitmap", kind)
			}
			if shape.Width != 3 || shape.Height != 2 || shape.HotX != 2 || shape.HotY != 1 {
				t.Fatalf("got %dx%d hot (%d,%d), want 3x2 hot (2,1)",
					shape.Width, shape.Height, shape.HotX, shape.HotY)
			}
			if !bytes.Equal(shape.BGRA, pixels) {
				t.Fatalf("cached pixels mismatch")
			}
		})
	}

	t.Run("missing cache entry hides pointer", func(t *testing.T) {
		cs := newTestCursorState(nil)
		refCur := buildSpiceCursor(cursorFlagFromCache, 999, 0, 0, 0, 0, 0, nil)
		if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, refCur)); err != nil {
			t.Fatalf("handle missing FROM_CACHE: %v", err)
		}
		kind, _, _ := cs.pointer()
		if kind != PointerHidden {
			t.Fatalf("kind = %v, want PointerHidden", kind)
		}
	})
}

func TestCursorInitClearsStaleCache(t *testing.T) {
	cs := newTestCursorState(nil)
	oldPix := []byte{0x10, 0x20, 0x30, 0xff}
	newPix := []byte{0xaa, 0xbb, 0xcc, 0xff}

	oldCur := buildSpiceCursor(cursorFlagCacheMe, 7, cursorTypeAlpha, 1, 1, 0, 0, oldPix)
	if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, oldCur)); err != nil {
		t.Fatalf("handle pre-init CACHE_ME: %v", err)
	}

	// CURSOR_INIT clears prior entries before inserting its own cursor.
	initCur := buildSpiceCursor(cursorFlagCacheMe, 8, cursorTypeAlpha, 1, 1, 0, 0, newPix)
	if err := cs.handle(msgCursorInit, buildCursorInitMsg(0, 0, 0, 0, 1, initCur)); err != nil {
		t.Fatalf("handle CURSOR_INIT: %v", err)
	}

	staleRef := buildSpiceCursor(cursorFlagFromCache, 7, 0, 1, 1, 0, 0, nil)
	if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, staleRef)); err != nil {
		t.Fatalf("handle stale FROM_CACHE: %v", err)
	}
	if kind, _, _ := cs.pointer(); kind != PointerHidden {
		t.Fatalf("stale pre-init entry survived CURSOR_INIT: kind = %v, want PointerHidden", kind)
	}

	freshRef := buildSpiceCursor(cursorFlagFromCache, 8, 0, 0, 0, 0, 0, nil)
	if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, freshRef)); err != nil {
		t.Fatalf("handle fresh FROM_CACHE: %v", err)
	}
	kind, shape, _ := cs.pointer()
	if kind != PointerBitmap || !bytes.Equal(shape.BGRA, newPix) {
		t.Fatalf("cursor cached during CURSOR_INIT was lost: kind=%v bgra=%x", kind, shape.BGRA)
	}
}

func TestCursorCacheRepeatedUpdateDoesNotEvictOtherEntries(t *testing.T) {
	cs := newTestCursorState(nil)
	pixA := []byte{0x01, 0x02, 0x03, 0xff}
	pixB := []byte{0xfe, 0xed, 0xfa, 0xff}

	curB := buildSpiceCursor(cursorFlagCacheMe, 2, cursorTypeAlpha, 1, 1, 0, 0, pixB)
	if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, curB)); err != nil {
		t.Fatalf("cache entry 2: %v", err)
	}

	// Repeatedly replacing entry 1 must not inflate cache count or evict entry 2.
	for i := 0; i < maxCursorCacheN+10; i++ {
		pixA[0] = byte(i)
		curA := buildSpiceCursor(cursorFlagCacheMe, 1, cursorTypeAlpha, 1, 1, 0, 0, pixA)
		if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, curA)); err != nil {
			t.Fatalf("update entry 1 iter %d: %v", i, err)
		}
	}

	cs.mu.Lock()
	gotLen := len(cs.cache)
	cs.mu.Unlock()
	if gotLen != 2 {
		t.Fatalf("cache len = %d, want 2", gotLen)
	}

	refB := buildSpiceCursor(cursorFlagFromCache, 2, 0, 0, 0, 0, 0, nil)
	if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, refB)); err != nil {
		t.Fatalf("lookup entry 2: %v", err)
	}
	kind, shape, _ := cs.pointer()
	if kind != PointerBitmap || !bytes.Equal(shape.BGRA, pixB) {
		t.Fatalf("entry 2 evicted by repeated updates to entry 1: kind=%v bgra=%x", kind, shape.BGRA)
	}

	// Capacity bound invariant: filling distinct entries stays <= maxCursorCacheN.
	for id := uint64(10); id < uint64(10+maxCursorCacheN+5); id++ {
		cur := buildSpiceCursor(cursorFlagCacheMe, id, cursorTypeAlpha, 1, 1, 0, 0, pixA)
		if err := cs.handle(msgCursorSet, buildCursorSetMsg(0, 0, 1, cur)); err != nil {
			t.Fatalf("insert id %d: %v", id, err)
		}
		cs.mu.Lock()
		n := len(cs.cache)
		cs.mu.Unlock()
		if n > maxCursorCacheN {
			t.Fatalf("cache len %d exceeded maxCursorCacheN %d at id %d", n, maxCursorCacheN, id)
		}
	}
}
