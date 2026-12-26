package x11

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func (c *testClient) createWindow(id uint32, x, y, w, h int, mask uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	put32(&payload, rootWindowID)
	put16(&payload, uint16(x))
	put16(&payload, uint16(y))
	put16(&payload, uint16(w))
	put16(&payload, uint16(h))
	put16(&payload, 0)
	put16(&payload, 1)
	put32(&payload, 0)
	if mask != 0 {
		put32(&payload, cwEventMask)
		put32(&payload, mask)
	} else {
		put32(&payload, 0)
	}
	c.send(opCreateWindow, 0, payload)
}

func (c *testClient) intern(name string) uint32 {
	c.t.Helper()
	var payload []byte
	put16(&payload, uint16(len(name)))
	put16(&payload, 0)
	payload = append(payload, name...)
	c.send(opInternAtom, 0, payload)
	rep := c.reply()
	return binary.LittleEndian.Uint32(rep[8:])
}

func (c *testClient) nextEvent(want byte) []byte {
	c.t.Helper()
	for {
		ev := c.read(32)
		if ev[0] == want {
			return ev
		}
	}
}

func TestPointerAndKeyboardInjection(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	const mask = maskKeyPress | maskKeyRelease | maskButtonPress | maskButtonRelease |
		maskPointerMotion | maskStructureNotify | maskFocusChange
	c.createWindow(id, 5, 7, 200, 120, mask)
	payload := []byte{}
	put32(&payload, id)
	c.send(opMapWindow, 0, payload)
	c.nextEvent(evMapNotify)

	server.SendFocus(id)
	ev := c.nextEvent(evFocusIn)
	if got := binary.LittleEndian.Uint32(ev[4:]); got != id {
		t.Fatalf("focus window = %#x, want %#x", got, id)
	}

	// Move into the window, then press and release button 1 at (30, 40).
	server.SendPointer(id, 10, 20, 0)
	ev = c.nextEvent(evMotionNotify)
	if x, y := int16(binary.LittleEndian.Uint16(ev[24:])), int16(binary.LittleEndian.Uint16(ev[26:])); x != 10 || y != 20 {
		t.Fatalf("motion coords = %d,%d", x, y)
	}
	if rx, ry := int16(binary.LittleEndian.Uint16(ev[20:])), int16(binary.LittleEndian.Uint16(ev[22:])); rx != 15 || ry != 27 {
		t.Fatalf("motion root coords = %d,%d", rx, ry)
	}
	server.SendPointer(id, 30, 40, 1)
	ev = c.nextEvent(evMotionNotify)
	if state := binary.LittleEndian.Uint16(ev[28:]); state != 0 {
		t.Fatalf("motion before press state = %#x", state)
	}
	ev = c.nextEvent(evButtonPress)
	if ev[1] != 1 || binary.LittleEndian.Uint16(ev[28:]) != 0 {
		t.Fatalf("button press detail=%d state=%#x", ev[1], binary.LittleEndian.Uint16(ev[28:]))
	}
	if x, y := int16(binary.LittleEndian.Uint16(ev[24:])), int16(binary.LittleEndian.Uint16(ev[26:])); x != 30 || y != 40 {
		t.Fatalf("press coords = %d,%d", x, y)
	}
	server.SendPointer(id, 30, 40, 0)
	ev = c.nextEvent(evButtonRelease)
	if ev[1] != 1 || binary.LittleEndian.Uint16(ev[28:]) != 1<<8 {
		t.Fatalf("button release detail=%d state=%#x", ev[1], binary.LittleEndian.Uint16(ev[28:]))
	}

	// Keyboard: plain key, shifted key, and release state.
	server.SendKey(id, 'a', true, false)
	ev = c.nextEvent(evKeyPress)
	if binary.LittleEndian.Uint16(ev[28:]) != 0 {
		t.Fatalf("key press state = %#x", binary.LittleEndian.Uint16(ev[28:]))
	}
	code := ev[1]
	server.SendKey(id, 'a', false, false)
	ev = c.nextEvent(evKeyRelease)
	if ev[1] != code || binary.LittleEndian.Uint16(ev[28:]) != 0 {
		t.Fatalf("key release code=%d state=%#x", ev[1], binary.LittleEndian.Uint16(ev[28:]))
	}
	server.SendKey(id, ksShiftL, true, false)
	ev = c.nextEvent(evKeyPress)
	if binary.LittleEndian.Uint16(ev[28:]) != 0 {
		t.Fatalf("shift press state = %#x", binary.LittleEndian.Uint16(ev[28:]))
	}
	server.SendKey(id, 'A', true, false)
	ev = c.nextEvent(evKeyPress)
	if binary.LittleEndian.Uint16(ev[28:]) != shiftMask {
		t.Fatalf("shifted key state = %#x", binary.LittleEndian.Uint16(ev[28:]))
	}
	server.SendKey(id, 'A', false, false)
	c.nextEvent(evKeyRelease)
	server.SendKey(id, ksShiftL, false, false)
	c.nextEvent(evKeyRelease)

	// Wheel button pair at the pointer position.
	server.SendWheel(id, 12, 14, 0, 1, 0)
	ev = c.nextEvent(evButtonPress)
	if ev[1] != 5 {
		t.Fatalf("wheel press detail = %d", ev[1])
	}
	c.nextEvent(evButtonRelease)

	// Focus moves between top-level windows.
	id2 := c.base | 2
	c.createWindow(id2, 0, 0, 50, 50, maskFocusChange|maskStructureNotify)
	payload = nil
	put32(&payload, id2)
	c.send(opMapWindow, 0, payload)
	c.nextEvent(evMapNotify)
	server.SendFocus(id2)
	ev = c.nextEvent(evFocusOut)
	if binary.LittleEndian.Uint32(ev[4:]) != id {
		t.Fatalf("focus out window = %#x", binary.LittleEndian.Uint32(ev[4:]))
	}
	ev = c.nextEvent(evFocusIn)
	if binary.LittleEndian.Uint32(ev[4:]) != id2 {
		t.Fatalf("focus in window = %#x", binary.LittleEndian.Uint32(ev[4:]))
	}
}

func TestLocalClipboardServedToClient(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	c.createWindow(id, 0, 0, 40, 30, 0)
	clipboard := c.intern("CLIPBOARD")
	utf8 := c.intern("UTF8_STRING")
	prop := c.intern("MOTTY_TEST")
	server.SetClipboard("hello, 世界")

	// GetSelectionOwner reports a non-None owner.
	var payload []byte
	put32(&payload, clipboard)
	c.send(opGetSelectionOwner, 0, payload)
	if owner := binary.LittleEndian.Uint32(c.reply()[8:]); owner == 0 {
		t.Fatal("local clipboard owner is None")
	}

	payload = nil
	put32(&payload, id)
	put32(&payload, clipboard)
	put32(&payload, utf8)
	put32(&payload, prop)
	put32(&payload, 0)
	c.send(opConvertSelection, 0, payload)
	ev := c.nextEvent(evSelectionNotify)
	if got := binary.LittleEndian.Uint32(ev[20:]); got != prop {
		t.Fatalf("SelectionNotify property = %d, want %d", got, prop)
	}
	payload = nil
	put32(&payload, id)
	put32(&payload, prop)
	put32(&payload, 0)
	put32(&payload, 0)
	put32(&payload, 1024)
	c.send(opGetProperty, 0, payload)
	rep := c.reply()
	if rep[1] != 8 {
		t.Fatalf("property format = %d", rep[1])
	}
	n := int(binary.LittleEndian.Uint32(rep[16:]))
	if got := string(rep[32 : 32+n]); got != "hello, 世界" {
		t.Fatalf("clipboard property = %q", got)
	}
}

func TestSplitInputDeliveringRequest(t *testing.T) {
	server := NewServer(Options{Width: 64, Height: 64})
	clientSide, serverSide := net.Pipe()
	done := make(chan struct{})
	go func() {
		_ = server.ServeConn(serverSide)
		close(done)
	}()
	defer func() {
		clientSide.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		server.Close()
	}()

	// A little-endian setup packet followed by an InternAtom request, sent
	// through a pipe that only accepts small pieces at a time.
	setup := []byte{'l', 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	name := "SPLIT_ATOM"
	req := make([]byte, pad4(8+len(name)))
	req[0] = opInternAtom
	binary.LittleEndian.PutUint16(req[2:], uint16(len(req)/4))
	binary.LittleEndian.PutUint16(req[4:], uint16(len(name)))
	binary.LittleEndian.PutUint16(req[6:], 0)
	copy(req[8:], name)
	data := append(setup, req...)
	go func() {
		for len(data) > 0 {
			n := min(2, len(data))
			if _, err := clientSide.Write(data[:n]); err != nil {
				return
			}
			data = data[n:]
		}
	}()

	prefix := make([]byte, 8)
	if _, err := io.ReadFull(clientSide, prefix); err != nil {
		t.Fatal(err)
	}
	length := int(binary.LittleEndian.Uint16(prefix[6:])) * 4
	if _, err := io.ReadFull(clientSide, make([]byte, length)); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 32)
	if _, err := io.ReadFull(clientSide, reply); err != nil {
		t.Fatal(err)
	}
	if reply[0] != 1 || binary.LittleEndian.Uint32(reply[8:]) == 0 {
		t.Fatalf("split request reply type=%d atom=%d", reply[0], binary.LittleEndian.Uint32(reply[8:]))
	}
}

type memoryConn struct{ bytes.Reader }

// Only the read loop owns the reader. Value receivers would copy its cursor.
func (*memoryConn) Write(p []byte) (int, error) { return len(p), nil }
func (*memoryConn) Close() error                { return nil }

func TestMemoryConnConcurrentReadWriteClose(t *testing.T) {
	conn := &memoryConn{*bytes.NewReader([]byte("request"))}
	done := make(chan struct{})
	// Use interface dispatch as in the server so inlining can't hide a receiver copy.
	go func(w io.WriteCloser) {
		defer close(done)
		if n, err := w.Write([]byte("reply")); err != nil || n != len("reply") {
			t.Errorf("Write = %d, %v", n, err)
		}
		if err := w.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}(conn)
	got, err := io.ReadAll(conn)
	<-done
	if err != nil || string(got) != "request" {
		t.Fatalf("ReadAll = %q, %v", got, err)
	}
}

func FuzzConnectionInput(f *testing.F) {
	setup := []byte{'l', 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	f.Add(append(append([]byte{}, setup...), 0, 0, 0, 1))
	f.Add(append(append([]byte{}, setup...), opInternAtom, 0, 2, 0, 3, 0, 0, 0, 'a', 'b', 'c', 0))
	f.Add(append(append([]byte{}, setup...), opCreateWindow, 0, 4, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 2, 0, 1))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<16 {
			t.Skip()
		}
		server := NewServer(Options{Width: 32, Height: 32})
		defer server.Close()
		_ = server.ServeConn(&memoryConn{*bytes.NewReader(data)})
	})
}

// A dialog may own the focus while only its child fields select key events.
func TestKeyboardDeliveryWithinFocusSubtree(t *testing.T) {
	server, c := startTestServer(t)
	top, dialog, user, password := c.base|1, c.base|2, c.base|3, c.base|4
	const keys = maskKeyPress | maskKeyRelease
	c.createWindow(top, 0, 0, 200, 120, keys)
	c.mapTestWindow(top)
	c.createChildWindow(dialog, top, 10, 10, 180, 100, 0)
	c.mapTestWindow(dialog)
	c.createChildWindow(user, dialog, 5, 5, 150, 30, keys)
	c.mapTestWindow(user)
	c.createChildWindow(password, dialog, 5, 50, 150, 30, keys)
	c.mapTestWindow(password)
	c.sync()
	setFocus := func(id uint32) {
		t.Helper()
		var payload []byte
		put32(&payload, id)
		put32(&payload, 0) // CurrentTime
		c.send(opSetInputFocus, 1, payload)
		c.sync()
	}
	checkKey := func(y int, want uint32) {
		t.Helper()
		server.SendPointer(top, 25, y, 0)
		server.SendKey(top, 'a', true, false)
		server.SendKey(top, 'a', false, false)
		events := filterEvents(c.syncSkippingEvents(), evKeyPress, evKeyRelease)
		if want == 0 {
			if len(events) != 0 {
				t.Fatalf("key escaped focus at y=%d: %v", y, events)
			}
			return
		}
		if len(events) != 2 {
			t.Fatalf("at y=%d got %d key events, want press and release for %#x", y, len(events), want)
		}
		for i, typ := range []byte{evKeyPress, evKeyRelease} {
			ev := events[i]
			if ev[0] != typ || ev[1] != 38 || binary.LittleEndian.Uint32(ev[12:]) != want {
				t.Fatalf("at y=%d got %v, want event %d for %#x", y, ev, typ, want)
			}
		}
	}

	setFocus(dialog)
	checkKey(25, user)
	checkKey(70, password)
	checkKey(48, 0) // No selection in the dialog gap. Do not leak to top.
	setFocus(user)
	checkKey(70, user) // Hovering a sibling must not steal explicit focus.
	setFocus(top)
	checkKey(48, top) // Unselected descendants propagate up to the focus.
	setFocus(focusNone)
	checkKey(25, 0)
}

func TestInputOnlyWindowAttributesAndTakeFocus(t *testing.T) {
	server, c := startTestServer(t)
	top, proxy := c.base|1, c.base|2

	// Top-level omits FocusChangeMask and advertises ICCCM globally active focus
	// (WM_HINTS.input=False and WM_PROTOCOLS includes WM_TAKE_FOCUS), matching Java XToolkit.
	c.createWindow(top, 0, 0, 200, 120, maskStructureNotify)
	wmProtocols := c.intern("WM_PROTOCOLS")
	wmDelete := c.intern("WM_DELETE_WINDOW")
	wmTakeFocus := c.intern("WM_TAKE_FOCUS")

	var prop []byte
	put32(&prop, top)
	put32(&prop, wmProtocols)
	put32(&prop, atomAtom)
	prop = append(prop, 32, 0, 0, 0)
	put32(&prop, 2)
	put32(&prop, wmDelete)
	put32(&prop, wmTakeFocus)
	c.send(opChangeProperty, 0, prop)

	prop = nil
	put32(&prop, top)
	put32(&prop, atomWMHints)
	put32(&prop, atomWMHints)
	prop = append(prop, 32, 0, 0, 0)
	put32(&prop, 3)
	put32(&prop, 3) // InputHint | StateHint
	put32(&prop, 0) // input = False
	put32(&prop, 1) // initial_state = NormalState
	c.send(opChangeProperty, 0, prop)

	// InputOnly focus proxy sets KeyPress/KeyRelease/FocusChange directly in CreateWindow.
	var create []byte
	put32(&create, proxy)
	put32(&create, top)
	put16(&create, 0)
	put16(&create, 0)
	put16(&create, 1)
	put16(&create, 1)
	put16(&create, 0)
	put16(&create, 2) // InputOnly
	put32(&create, 0)
	put32(&create, cwEventMask)
	put32(&create, maskKeyPress|maskKeyRelease|maskFocusChange)
	c.send(opCreateWindow, 0, create)
	c.mapTestWindow(proxy)
	c.mapTestWindow(top)
	c.syncSkippingEvents()

	server.SendFocus(top)
	evs := filterEvents(c.syncSkippingEvents(), evFocusIn, evClientMessage)
	if len(evs) != 1 || evs[0][0] != evClientMessage {
		t.Fatalf("SendFocus events = %v, want single WM_TAKE_FOCUS ClientMessage", evs)
	}
	cm := evs[0]
	if got := binary.LittleEndian.Uint32(cm[4:]); got != top {
		t.Fatalf("WM_TAKE_FOCUS window = %#x, want %#x", got, top)
	}
	if got := binary.LittleEndian.Uint32(cm[8:]); got != wmProtocols {
		t.Fatalf("WM_TAKE_FOCUS message type = %d, want %d", got, wmProtocols)
	}
	if got := binary.LittleEndian.Uint32(cm[12:]); got != wmTakeFocus {
		t.Fatalf("WM_TAKE_FOCUS atom = %d, want %d", got, wmTakeFocus)
	}
	if ts := binary.LittleEndian.Uint32(cm[16:]); ts == 0 {
		t.Fatalf("WM_TAKE_FOCUS timestamp = 0, want non-zero server time")
	}

	// Client moves focus to its InputOnly proxy; proxy must receive FocusIn and keys.
	setFocus := func(id uint32) {
		var p []byte
		put32(&p, id)
		put32(&p, 0)
		c.send(opSetInputFocus, 1, p)
	}
	setFocus(proxy)
	evs = filterEvents(c.syncSkippingEvents(), evFocusIn)
	if len(evs) != 1 || binary.LittleEndian.Uint32(evs[0][4:]) != proxy {
		t.Fatalf("proxy FocusIn events = %v, want FocusIn on %#x", evs, proxy)
	}

	server.SendKey(top, ksBackSpace, true, false)
	server.SendKey(top, ksBackSpace, false, false)
	evs = filterEvents(c.syncSkippingEvents(), evKeyPress, evKeyRelease)
	if len(evs) != 2 || evs[0][0] != evKeyPress || evs[1][0] != evKeyRelease ||
		binary.LittleEndian.Uint32(evs[0][12:]) != proxy || binary.LittleEndian.Uint32(evs[1][12:]) != proxy {
		t.Fatalf("proxy key events = %v, want KeyPress+KeyRelease on %#x", evs, proxy)
	}

	// Defocusing the top-level must notify and clear focus on the descendant proxy
	// so refocusing the top-level later lets the client re-acquire FocusIn.
	server.SendFocus(0)
	evs = filterEvents(c.syncSkippingEvents(), evFocusOut)
	if len(evs) != 1 || binary.LittleEndian.Uint32(evs[0][4:]) != proxy {
		t.Fatalf("SendFocus(0) events = %v, want FocusOut on %#x", evs, proxy)
	}
	server.SendFocus(top)
	evs = filterEvents(c.syncSkippingEvents(), evClientMessage)
	if len(evs) != 1 || binary.LittleEndian.Uint32(evs[0][12:]) != wmTakeFocus {
		t.Fatalf("second SendFocus events = %v, want WM_TAKE_FOCUS", evs)
	}
	setFocus(proxy)
	evs = filterEvents(c.syncSkippingEvents(), evFocusIn)
	if len(evs) != 1 || binary.LittleEndian.Uint32(evs[0][4:]) != proxy {
		t.Fatalf("refocused proxy events = %v, want FocusIn on %#x", evs, proxy)
	}
}
