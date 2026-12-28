package x11

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type eventLog struct {
	mu     sync.Mutex
	events []Event
}

func (l *eventLog) add(e Event) {
	l.mu.Lock()
	l.events = append(l.events, e)
	l.mu.Unlock()
}

func (l *eventLog) snapshot() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Event(nil), l.events...)
}

func (l *eventLog) waitFor(t *testing.T, want Event) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		for _, e := range l.snapshot() {
			if e == want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for event %+v; got %+v", want, l.snapshot())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func startNotifyTestServer(t *testing.T) (*Server, *testClient, *eventLog) {
	t.Helper()
	log := &eventLog{}
	server := NewServer(Options{Notify: log.add})
	clientSide, serverSide := net.Pipe()
	setup := []byte{'l', 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	done := make(chan struct{})
	go func() {
		_ = server.Serve(setup, serverSide)
		close(done)
	}()
	c := &testClient{t: t, conn: clientSide}
	prefix := make([]byte, 8)
	if _, err := io.ReadFull(clientSide, prefix); err != nil {
		t.Fatal(err)
	}
	length := int(binary.LittleEndian.Uint16(prefix[6:]))
	body := make([]byte, length*4)
	if _, err := io.ReadFull(clientSide, body); err != nil {
		t.Fatal(err)
	}
	c.base = binary.LittleEndian.Uint32(body[4:])
	c.mask = binary.LittleEndian.Uint32(body[8:])
	t.Cleanup(func() {
		clientSide.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		server.Close()
	})
	return server, c, log
}

func (c *testClient) createOverrideWindow(id uint32, x, y, w, h int, eventMask, backPixel uint32) {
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
	mask := uint32(cwBackPixel | cwOverrideRedirect)
	if eventMask != 0 {
		mask |= cwEventMask
	}
	put32(&payload, mask)
	put32(&payload, backPixel)
	put32(&payload, 1)
	if eventMask != 0 {
		put32(&payload, eventMask)
	}
	c.send(opCreateWindow, 0, payload)
}

func (c *testClient) configureTestWindow(id uint32, mask uint32, values ...uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	put16(&payload, uint16(mask))
	put16(&payload, 0)
	for _, v := range values {
		put32(&payload, v)
	}
	c.send(opConfigureWindow, 0, payload)
}

func (c *testClient) unmapTestWindow(id uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	c.send(opUnmapWindow, 0, payload)
}

func (c *testClient) destroyTestWindow(id uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	c.send(opDestroyWindow, 0, payload)
}

func snapshotRGB(t *testing.T, server *Server, id uint32, x, y int) (byte, byte, byte) {
	t.Helper()
	pix, w, h, ok := server.Snapshot(id)
	if !ok {
		t.Fatalf("snapshot of window %#x failed", id)
	}
	if x < 0 || y < 0 || x >= w || y >= h {
		t.Fatalf("pixel %d,%d outside %dx%d snapshot", x, y, w, h)
	}
	i := (y*w + x) * 4
	return pix[i+2], pix[i+1], pix[i]
}

func requirePixel(t *testing.T, server *Server, id uint32, x, y int, wantR, wantG, wantB byte, what string) {
	t.Helper()
	r, g, b := snapshotRGB(t, server, id, x, y)
	if r != wantR || g != wantG || b != wantB {
		t.Fatalf("%s: pixel %#x (%d,%d) = rgb(%d,%d,%d), want rgb(%d,%d,%d)",
			what, id, x, y, r, g, b, wantR, wantG, wantB)
	}
}

func TestOverrideRedirectPopupComposesIntoHost(t *testing.T) {
	server, c, log := startNotifyTestServer(t)
	host1 := c.base | 1
	host2 := c.base | 2
	popup := c.base | 3
	c.createTestWindow(host1, 0, 0, 120, 80, 0, 0xff0000)
	c.createTestWindow(host2, 0, 0, 120, 80, 0, 0x0000ff)
	c.createOverrideWindow(popup, 10, 10, 40, 20, 0, 0x00ff00)
	c.mapTestWindow(host1)
	c.mapTestWindow(host2)
	c.sync()
	log.waitFor(t, Event{Kind: EventMapped, Window: host2})
	server.SendFocus(host2)

	c.mapTestWindow(popup)
	c.sync()
	log.waitFor(t, Event{Kind: EventUpdated, Window: host2})

	requirePixel(t, server, host2, 15, 15, 0, 255, 0, "popup inside active host")
	requirePixel(t, server, host2, 100, 70, 0, 0, 255, "host background around popup")
	requirePixel(t, server, host1, 15, 15, 255, 0, 0, "inactive host stays unchanged")

	for _, e := range log.snapshot() {
		if e.Kind == EventMapped && e.Window == popup {
			t.Fatalf("hosted popup emitted EventMapped: %+v", e)
		}
	}

	// Moving the popup repaints its old and new positions in the host.
	c.configureTestWindow(popup, configX|configY, 70, 50)
	c.sync()
	log.waitFor(t, Event{Kind: EventUpdated, Window: host2})
	requirePixel(t, server, host2, 15, 15, 0, 0, 255, "old popup position cleared")
	requirePixel(t, server, host2, 75, 55, 0, 255, 0, "new popup position painted")

	// A popup positioned outside the host is clamped into its bounds.
	c.configureTestWindow(popup, configX|configY, 500, 500)
	c.sync()
	requirePixel(t, server, host2, 85, 65, 0, 255, 0, "clamped popup painted")
	requirePixel(t, server, host2, 70, 50, 0, 0, 255, "background at old position")

	// Unmapping a hosted popup clears it without a separate window lifecycle.
	c.unmapTestWindow(popup)
	c.sync()
	requirePixel(t, server, host2, 85, 65, 0, 0, 255, "unmapped popup cleared")
	for _, e := range log.snapshot() {
		if e.Kind == EventUnmapped && e.Window == popup {
			t.Fatalf("hosted popup emitted EventUnmapped: %+v", e)
		}
	}

	// Losing the host promotes the still-mapped popup to a content window.
	c.mapTestWindow(popup)
	c.sync()
	log.waitFor(t, Event{Kind: EventUpdated, Window: host2})
	c.destroyTestWindow(host2)
	c.sync()
	log.waitFor(t, Event{Kind: EventMapped, Window: popup})
	requirePixel(t, server, popup, 5, 5, 0, 255, 0, "promoted popup content")
	requirePixel(t, server, host1, 15, 15, 255, 0, 0, "remaining host unchanged")
}

func TestPopupHostSelectionPrefersActiveOverlapPointerAndTopmost(t *testing.T) {
	server, c, _ := startNotifyTestServer(t)
	hostA := c.base | 1
	hostB := c.base | 2
	popup := c.base | 3
	c.createTestWindow(hostA, 0, 0, 100, 100, 0, 0xff0000)
	c.createTestWindow(hostB, 100, 0, 100, 100, 0, 0x0000ff)
	c.sync()
	c.mapTestWindow(hostA)
	c.mapTestWindow(hostB)
	c.sync()

	// Without focus or pointer state, the greatest overlap chooses hostB.
	c.createOverrideWindow(popup, 95, 10, 40, 20, 0, 0x00ff00)
	c.mapTestWindow(popup)
	c.sync()
	// hostB's content starts at x=100, so the popup is clamped to its left edge.
	requirePixel(t, server, hostB, 5, 15, 0, 255, 0, "overlap hostB")
	requirePixel(t, server, hostA, 95, 15, 255, 0, 0, "non-host hostA")

	// Moving the popup away from every host falls back to the topmost host.
	c.configureTestWindow(popup, configX|configY, 500, 500)
	c.sync()
	requirePixel(t, server, hostB, 65, 85, 0, 255, 0, "topmost fallback hostB")
	requirePixel(t, server, hostA, 65, 85, 255, 0, 0, "hostA untouched")

	// With no active window or overlap, the pointer's top-level hosts it.
	c.unmapTestWindow(popup)
	c.sync()
	server.SendPointer(hostA, 10, 10, 0)
	c.mapTestWindow(popup)
	c.sync()
	requirePixel(t, server, hostA, 65, 85, 0, 255, 0, "pointer hostA")
	requirePixel(t, server, hostB, 65, 85, 0, 0, 255, "hostB released popup")

	// The active window takes precedence and rehosts the mapped popup.
	server.SendFocus(hostB)
	requirePixel(t, server, hostB, 65, 85, 0, 255, 0, "active hostB after focus")
	requirePixel(t, server, hostA, 65, 85, 255, 0, 0, "hostA released popup")
}

func TestPointerEventsRouteToComposedPopup(t *testing.T) {
	server, c, _ := startNotifyTestServer(t)
	host := c.base | 1
	popup := c.base | 2
	const mask = maskPointerMotion | maskButtonPress | maskButtonRelease |
		maskKeyPress | maskKeyRelease | maskEnterWindow | maskLeaveWindow
	c.createTestWindow(host, 0, 0, 200, 150, mask, 0xff0000)
	c.createOverrideWindow(popup, 30, 20, 80, 40, mask, 0x00ff00)
	c.mapTestWindow(host)
	c.syncSkippingEvents()
	c.mapTestWindow(popup)
	c.syncSkippingEvents()
	server.SendFocus(host)
	c.syncSkippingEvents()

	// (40,30) in the host lands at (10,10) inside the popup.
	server.SendPointer(host, 40, 30, 0)
	events := c.syncSkippingEvents()
	if got := findEvent(events, evMotionNotify, popup); got == nil {
		t.Fatalf("no motion event on popup: %+v", events)
	} else if x, y := int16(binary.LittleEndian.Uint16(got[24:])), int16(binary.LittleEndian.Uint16(got[26:])); x != 10 || y != 10 {
		t.Fatalf("popup motion coords = %d,%d, want 10,10", x, y)
	} else if rx, ry := int16(binary.LittleEndian.Uint16(got[20:])), int16(binary.LittleEndian.Uint16(got[22:])); rx != 40 || ry != 30 {
		t.Fatalf("popup motion root coords = %d,%d, want 40,30", rx, ry)
	}
	if eventsOf(events, evMotionNotify, host) != 0 {
		t.Fatal("motion inside popup also delivered to host")
	}

	server.SendPointer(host, 40, 30, 1)
	events = c.syncSkippingEvents()
	press := findEvent(events, evButtonPress, popup)
	if press == nil || press[1] != 1 {
		t.Fatalf("no button 1 press on popup: %+v", events)
	}
	if x, y := int16(binary.LittleEndian.Uint16(press[24:])), int16(binary.LittleEndian.Uint16(press[26:])); x != 10 || y != 10 {
		t.Fatalf("popup press coords = %d,%d, want 10,10", x, y)
	}
	if eventsOf(events, evButtonPress, host) != 0 {
		t.Fatal("press inside popup also delivered to host")
	}
	server.SendPointer(host, 40, 30, 0)
	events = c.syncSkippingEvents()
	if rel := findEvent(events, evButtonRelease, popup); rel == nil || rel[1] != 1 {
		t.Fatalf("no button 1 release on popup: %+v", events)
	}

	// Keyboard events still go to the ordinary focus target, not the popup.
	server.SendKey(host, 'a', true, false)
	events = c.syncSkippingEvents()
	if findEvent(events, evKeyPress, host) == nil {
		t.Fatalf("key press not delivered to focused host: %+v", events)
	}
	if eventsOf(events, evKeyPress, popup) != 0 {
		t.Fatal("popup received keyboard focus")
	}
	server.SendKey(host, 'a', false, false)
	_ = c.syncSkippingEvents()

	// Moving off the popup returns motion and crossings to the host.
	server.SendPointer(host, 5, 5, 0)
	events = c.syncSkippingEvents()
	if got := findEvent(events, evMotionNotify, host); got == nil {
		t.Fatalf("no motion event on host after leaving popup: %+v", events)
	} else if x, y := int16(binary.LittleEndian.Uint16(got[24:])), int16(binary.LittleEndian.Uint16(got[26:])); x != 5 || y != 5 {
		t.Fatalf("host motion coords = %d,%d, want 5,5", x, y)
	}
	if findEvent(events, evLeaveNotify, popup) == nil {
		t.Fatalf("no LeaveNotify on popup: %+v", events)
	}
}

func findEvent(events [][]byte, typ byte, window uint32) []byte {
	for _, ev := range events {
		if ev[0]&0x7f == typ && binary.LittleEndian.Uint32(ev[12:]) == window {
			return ev
		}
	}
	return nil
}

func eventsOf(events [][]byte, typ byte, window uint32) int {
	n := 0
	for _, ev := range events {
		if ev[0]&0x7f == typ && binary.LittleEndian.Uint32(ev[12:]) == window {
			n++
		}
	}
	return n
}

// Swing completion lists are managed, undecorated transients. Opening a
// native window for one deactivates the editor and dismisses the list.
func TestManagedCompletionPopupKeepsOwnerFocus(t *testing.T) {
	s, c, log := startNotifyTestServer(t)
	owner, field, other, popup := c.base|1, c.base|2, c.base|3, c.base|4
	motif := c.intern("_MOTIF_WM_HINTS")
	transient := c.intern("WM_TRANSIENT_FOR")
	c.createTestWindow(owner, 20, 10, 200, 120, 0, 0xff0000)
	c.createChildWindow(field, owner, 0, 0, 1, 1, maskKeyPress|maskFocusChange)
	c.createTestWindow(other, 20, 10, 200, 120, 0, 0x0000ff)
	c.mapTestWindow(field)
	c.mapTestWindow(owner)
	c.mapTestWindow(other)
	c.syncSkippingEvents()
	log.waitFor(t, Event{Kind: EventMapped, Window: owner})
	s.SendFocus(owner)
	c.send(opSetInputFocus, 1, littleEndianWords(field, 0))
	c.syncSkippingEvents()

	c.createTestWindow(popup, 50, 30, 60, 30, maskButtonPress|maskKeyPress|maskExposure, 0x00ff00)
	c.changeProperty(0, popup, transient, atomWindow, 32, littleEndianWords(owner))
	c.changeProperty(0, popup, motif, motif, 32, littleEndianWords(2, 0, 0, 0, 0))
	c.changeProperty(0, popup, atomWMHints, atomWMHints, 32, littleEndianWords(1, 0))
	c.mapTestWindow(popup)
	c.syncSkippingEvents()
	requirePixel(t, s, owner, 35, 25, 0, 255, 0, "completion list inside owner")
	log.waitFor(t, Event{Kind: EventUpdated, Window: owner})

	s.SendPointer(owner, 35, 25, 1)
	s.SendPointer(owner, 35, 25, 0)
	s.SendKey(owner, 'a', true, false)
	s.SendKey(owner, 'a', false, false)
	evs := c.syncSkippingEvents()
	if findEvent(evs, evButtonPress, popup) == nil || findEvent(evs, evKeyPress, field) == nil ||
		len(filterEvents(evs, evFocusOut)) != 0 {
		t.Fatalf("expected popup click and uninterrupted field input, got %v", evs)
	}

	c.configureTestWindow(popup, configX|configHeight, 110, 50)
	if len(filterEvents(c.syncSkippingEvents(), evExpose)) == 0 {
		t.Fatal("resized list did not receive Expose")
	}
	requirePixel(t, s, owner, 35, 25, 255, 0, 0, "old list position cleared")
	requirePixel(t, s, owner, 95, 65, 0, 255, 0, "resized list")
	s.SendFocus(other)
	requirePixel(t, s, other, 95, 65, 0, 0, 255, "list must not follow focus")
	requirePixel(t, s, owner, 95, 65, 0, 255, 0, "list stays with owner")
	c.unmapTestWindow(popup)
	c.syncSkippingEvents()
	requirePixel(t, s, owner, 95, 65, 255, 0, 0, "dismissed list")
	for _, event := range log.snapshot() {
		if event.Window == popup && event.Kind == EventMapped {
			t.Fatal("completion list opened an independent native window")
		}
	}
}

func TestManagedTransientAcceptingFocusStaysIndependent(t *testing.T) {
	s, c, log := startNotifyTestServer(t)
	owner, dialog := c.base|1, c.base|2
	motif := c.intern("_MOTIF_WM_HINTS")
	transient := c.intern("WM_TRANSIENT_FOR")
	protocols, takeFocus := c.intern("WM_PROTOCOLS"), c.intern("WM_TAKE_FOCUS")
	c.createTestWindow(owner, 0, 0, 100, 80, 0, 0xff0000)
	c.mapTestWindow(owner)
	c.createTestWindow(dialog, 0, 0, 40, 30, 0, 0x00ff00)
	c.changeProperty(0, dialog, transient, atomWindow, 32, littleEndianWords(owner))
	c.changeProperty(0, dialog, motif, motif, 32, littleEndianWords(2, 0, 0, 0, 0))
	c.changeProperty(0, dialog, atomWMHints, atomWMHints, 32, littleEndianWords(1, 0))
	c.changeProperty(0, dialog, protocols, atomAtom, 32, littleEndianWords(takeFocus))
	c.mapTestWindow(dialog)
	c.sync()
	log.waitFor(t, Event{Kind: EventMapped, Window: dialog})
	requirePixel(t, s, owner, 5, 5, 255, 0, 0, "focusable dialog stays separate")

	// A toolkit can change focus policy without unmapping the window.
	c.changeProperty(0, dialog, protocols, atomAtom, 32, nil)
	c.sync()
	log.waitFor(t, Event{Kind: EventUnmapped, Window: dialog})
	requirePixel(t, s, owner, 5, 5, 0, 255, 0, "non-activating list")
	c.changeProperty(0, dialog, atomWMHints, atomWMHints, 32, littleEndianWords(1, 1))
	c.sync()
	requirePixel(t, s, dialog, 5, 5, 0, 255, 0, "dialog accepts direct input")
	requirePixel(t, s, owner, 5, 5, 255, 0, 0, "owner uncovered")
}
