package x11

import (
	"slices"
	"testing"
)

type dragEvent struct {
	kind, button       byte
	window             uint32
	x, y, rootX, rootY int16
	state              uint16
}

func requireDragEvents(t *testing.T, events [][]byte, want ...dragEvent) {
	t.Helper()
	var got []dragEvent
	for _, ev := range filterEvents(events, evButtonPress, evMotionNotify, evButtonRelease) {
		e := parseCrossing(ev) // Pointer events share the same coordinate fields.
		if e.root != rootWindowID || e.child != 0 || ev[30] != 1 {
			t.Fatalf("unexpected pointer event: %+v", e)
		}
		got = append(got, dragEvent{e.typ, e.detail, e.window, e.x, e.y, e.rootX, e.rootY, e.state})
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestPointerDragAcrossSiblings(t *testing.T) {
	for _, mask := range []uint32{1 << 13, maskButton1Motion} { // ButtonMotionMask, Button1MotionMask
		s, c := startTestServer(t)
		top, a, b := c.base|1, c.base|2, c.base|3
		mask |= maskButtonPress | maskButtonRelease | maskEnterWindow | maskLeaveWindow
		c.createWindow(top, 20, 30, 200, 100, 0)
		c.createChildWindow(a, top, 10, 10, 50, 50, mask)
		c.createChildWindow(b, top, 90, 10, 50, 50, mask)
		c.mapTestWindow(top)
		c.mapTestWindow(a)
		c.mapTestWindow(b)
		c.sync()

		s.SendPointer(top, 20, 20, 1)
		s.SendPointer(top, 25, 25, 1)
		s.SendPointer(top, 100, 20, 1)
		s.SendPointer(top, 5, 5, 1)
		s.SendPointer(top, 105, 25, 0) // Last move precedes the release.
		s.SendPointer(top, 105, 25, 1)
		s.SendPointer(top, 105, 25, 0)
		events := c.syncSkippingEvents()
		requireDragEvents(t, events,
			dragEvent{evButtonPress, 1, a, 10, 10, 40, 50, 0},
			dragEvent{evMotionNotify, 0, a, 15, 15, 45, 55, 1 << 8},
			dragEvent{evMotionNotify, 0, a, 90, 10, 120, 50, 1 << 8},
			dragEvent{evMotionNotify, 0, a, -5, -5, 25, 35, 1 << 8},
			dragEvent{evMotionNotify, 0, a, 95, 15, 125, 55, 1 << 8},
			dragEvent{evButtonRelease, 1, a, 95, 15, 125, 55, 1 << 8},
			dragEvent{evButtonPress, 1, b, 15, 15, 125, 55, 0},
			dragEvent{evButtonRelease, 1, b, 15, 15, 125, 55, 1 << 8})
		// While grabbed, only A sees the crossing. B enters on ungrab,
		// after the release has cleared the button state.
		const flags = crossingFlagFocus | crossingFlagSameScreen
		requireCrossings(t, events,
			crossingEvent{evEnterNotify, notifyAncestor, rootWindowID, a, 0, 40, 50, 10, 10, 0, notifyNormal, flags},
			crossingEvent{evLeaveNotify, notifyNonlinear, rootWindowID, a, 0, 120, 50, 90, 10, 1 << 8, notifyNormal, flags},
			crossingEvent{evLeaveNotify, notifyNonlinear, rootWindowID, a, 0, 125, 55, 95, 15, 0, notifyUngrab, flags},
			crossingEvent{evEnterNotify, notifyNonlinear, rootWindowID, b, 0, 125, 55, 15, 15, 0, notifyUngrab, flags})
	}
}

// Active grabs use the request mask even when the window selected no
// events. With owner-events, normal delivery to the same client wins.
func TestPointerGrabRouting(t *testing.T) {
	for _, owner := range []byte{0, 1} {
		s, c := startTestServer(t)
		a, b := c.base|1, c.base|2
		c.createWindow(a, 20, 30, 100, 100, 0)
		c.createWindow(b, 200, 100, 100, 100, maskButtonPress|maskButtonRelease|maskButton1Motion)
		c.mapTestWindow(a)
		c.mapTestWindow(b)
		c.sync()
		s.SendPointer(a, 10, 10, 1)
		var p []byte
		put32(&p, a)
		put16(&p, maskButton1Motion|maskButtonRelease)
		p = append(p, 1, 1) // Async pointer and keyboard
		put32(&p, 0)
		put32(&p, 0)
		put32(&p, 0)
		c.send(opGrabPointer, owner, p)
		if rep := c.reply(); rep[1] != 0 {
			t.Fatalf("GrabPointer status %d", rep[1])
		}
		s.SendPointer(b, 5, 5, 0)
		if owner == 0 {
			requireDragEvents(t, c.syncSkippingEvents(),
				dragEvent{evMotionNotify, 0, a, 185, 75, 205, 105, 1 << 8},
				dragEvent{evButtonRelease, 1, a, 185, 75, 205, 105, 1 << 8})
			// An explicit grab outlives button-up and filters unselected presses.
			s.SendPointer(b, 5, 5, 1)
			requireDragEvents(t, c.syncSkippingEvents())
		} else {
			requireDragEvents(t, c.syncSkippingEvents(),
				dragEvent{evMotionNotify, 0, b, 5, 5, 205, 105, 1 << 8},
				dragEvent{evButtonRelease, 1, b, 5, 5, 205, 105, 1 << 8})
			s.SendPointer(b, 5, 5, 1)
			requireDragEvents(t, c.syncSkippingEvents(), dragEvent{evButtonPress, 1, b, 5, 5, 205, 105, 0})
		}
		c.send(opUngrabPointer, 0, make([]byte, 4))
		c.sync()
		s.SendPointer(b, 5, 5, 0)
		requireDragEvents(t, c.syncSkippingEvents(), dragEvent{evButtonRelease, 1, b, 5, 5, 205, 105, 1 << 8})
	}
}

func TestPointerDragMappedButtons(t *testing.T) {
	s, c := startTestServer(t)
	top, a := c.base|1, c.base|2
	c.createWindow(top, 0, 0, 200, 100, maskButtonPress|maskButtonRelease)
	c.createChildWindow(a, top, 10, 10, 50, 50, maskButtonPress|maskButtonRelease|maskButton3Motion)
	c.mapTestWindow(top)
	c.mapTestWindow(a)
	mapping := c.pointerMapping()
	mapping[0], mapping[1], mapping[2] = 3, 0, 1
	if status := c.setPointerMapping(mapping); status != 0 {
		t.Fatalf("mapping status %d", status)
	}
	c.syncSkippingEvents()
	s.SendPointer(top, 20, 20, 1)
	s.SendPointer(top, 70, 20, 1|8)
	s.SendPointer(top, 70, 20, 8)
	s.SendPointer(top, 80, 20, 2) // Back released, only a disabled button held.
	s.SendPointer(top, 80, 20, 0)
	s.SendPointer(top, 80, 20, 4)
	s.SendPointer(top, 80, 20, 0)
	requireDragEvents(t, c.syncSkippingEvents(),
		dragEvent{evButtonPress, 3, a, 10, 10, 20, 20, 0},
		dragEvent{evMotionNotify, 0, a, 60, 10, 70, 20, 1 << 10},
		dragEvent{evButtonPress, 8, a, 60, 10, 70, 20, 1 << 10},
		dragEvent{evButtonRelease, 3, a, 60, 10, 70, 20, 1 << 10},
		dragEvent{evButtonRelease, 8, a, 70, 10, 80, 20, 0},
		dragEvent{evButtonPress, 1, top, 80, 20, 80, 20, 0},
		dragEvent{evButtonRelease, 1, top, 80, 20, 80, 20, 1 << 8})
}

func TestPointerDragOwnerEventsAndUnmap(t *testing.T) {
	s, c := startTestServer(t)
	top, a, b := c.base|1, c.base|2, c.base|3
	const mask = maskButtonPress | maskButtonRelease | maskButton1Motion
	c.createWindow(top, 0, 0, 200, 100, 0)
	c.createChildWindow(a, top, 10, 10, 50, 50, mask|maskOwnerGrabButton)
	c.createChildWindow(b, top, 90, 10, 50, 50, mask)
	c.mapTestWindow(top)
	c.mapTestWindow(a)
	c.mapTestWindow(b)
	c.sync()

	s.SendPointer(top, 20, 20, 1)
	s.SendPointer(top, 100, 20, 1) // Normal delivery to B.
	s.SendPointer(top, 70, 20, 1)  // No selection here, so fall back to A.
	requireDragEvents(t, c.syncSkippingEvents(),
		dragEvent{evButtonPress, 1, a, 10, 10, 20, 20, 0},
		dragEvent{evMotionNotify, 0, b, 10, 10, 100, 20, 1 << 8},
		dragEvent{evMotionNotify, 0, a, 60, 10, 70, 20, 1 << 8})
	c.unmapTestWindow(a)
	c.mapTestWindow(a)
	c.sync()
	s.SendPointer(top, 75, 20, 0)
	requireDragEvents(t, c.syncSkippingEvents())
}

func TestPointerDragChangeActiveMask(t *testing.T) {
	s, c := startTestServer(t)
	top, a := c.base|1, c.base|2
	c.createWindow(top, 0, 0, 200, 100, 0)
	c.createChildWindow(a, top, 10, 10, 50, 50, maskButtonPress)
	c.mapTestWindow(top)
	c.mapTestWindow(a)
	c.sync()
	s.SendPointer(top, 20, 20, 1)
	requireDragEvents(t, c.syncSkippingEvents(), dragEvent{evButtonPress, 1, a, 10, 10, 20, 20, 0})
	var p []byte
	put32(&p, 0) // cursor
	put32(&p, 0) // CurrentTime
	put16(&p, maskButtonMotion|maskButtonRelease)
	c.send(opChangeActivePointerGrab, 0, p)
	c.sync()
	s.SendPointer(top, 100, 20, 0)
	requireDragEvents(t, c.syncSkippingEvents(),
		dragEvent{evMotionNotify, 0, a, 90, 10, 100, 20, 1 << 8},
		dragEvent{evButtonRelease, 1, a, 90, 10, 100, 20, 1 << 8})
}

func TestPointerGrabAfterPropagatedPress(t *testing.T) {
	s, c := startTestServer(t)
	top, child := c.base|1, c.base|2
	const crossings = maskEnterWindow | maskLeaveWindow
	c.createWindow(top, 20, 30, 200, 100, crossings|maskButtonPress|maskButtonRelease)
	c.createChildWindow(child, top, 10, 10, 50, 50, crossings)
	c.mapTestWindow(top)
	c.mapTestWindow(child)
	c.sync()
	s.SendPointer(top, 20, 20, 0)
	c.syncSkippingEvents()

	// The automatic grab takes effect after the press has propagated.
	// The crossings and release see the mapped button down, including
	// for a wheel step synthesized as a press/release pair.
	for _, button := range []byte{1, 4} {
		if button == 1 {
			s.SendPointer(top, 20, 20, 1)
			s.SendPointer(top, 20, 20, 0)
		} else {
			s.SendWheel(top, 20, 20, 0, -1, 0)
		}
		events := c.syncSkippingEvents()
		if len(events) != 6 || events[0][0] != evButtonPress || events[3][0] != evButtonRelease {
			t.Fatalf("button %d: want press, grab crossings, release, ungrab crossings, got %v", button, events)
		}
		held := uint16(1) << (7 + button)
		if e := parseCrossing(events[0]); e.window != top || e.child != child || e.detail != button || e.state != 0 {
			t.Fatalf("propagated press = %+v", e)
		}
		if e := parseCrossing(events[3]); e.window != top || e.child != child || e.detail != button || e.state != held {
			t.Fatalf("grabbed release = %+v", e)
		}
		const flags = crossingFlagFocus | crossingFlagSameScreen
		requireCrossings(t, events,
			crossingEvent{evLeaveNotify, notifyAncestor, rootWindowID, child, 0, 40, 50, 10, 10, held, notifyGrab, flags},
			crossingEvent{evEnterNotify, notifyInferior, rootWindowID, top, 0, 40, 50, 20, 20, held, notifyGrab, flags},
			crossingEvent{evLeaveNotify, notifyInferior, rootWindowID, top, 0, 40, 50, 20, 20, 0, notifyUngrab, flags},
			crossingEvent{evEnterNotify, notifyAncestor, rootWindowID, child, 0, 40, 50, 10, 10, 0, notifyUngrab, flags})
	}
}

func TestPointerGrabUnmapCrossings(t *testing.T) {
	for _, overSibling := range []bool{false, true} {
		s, c := startTestServer(t)
		top, a, b := c.base|1, c.base|2, c.base|3
		const mask = maskButtonPress | maskButtonRelease | maskEnterWindow | maskLeaveWindow
		c.createWindow(top, 20, 30, 200, 100, mask)
		c.createChildWindow(a, top, 10, 10, 50, 50, mask)
		c.createChildWindow(b, top, 90, 10, 50, 50, mask)
		c.mapTestWindow(top)
		c.mapTestWindow(a)
		c.mapTestWindow(b)
		c.sync()
		s.SendPointer(top, 20, 20, 1)
		if overSibling {
			s.SendPointer(top, 100, 20, 1)
		}
		c.syncSkippingEvents()
		c.unmapTestWindow(a)
		events := c.syncSkippingEvents()
		const flags = crossingFlagFocus | crossingFlagSameScreen
		if overSibling {
			// The physical pointer stays over B. Only the grab changes.
			requireCrossings(t, events,
				crossingEvent{evLeaveNotify, notifyNonlinear, rootWindowID, a, 0, 120, 50, 90, 10, 1 << 8, notifyUngrab, flags},
				crossingEvent{evEnterNotify, notifyNonlinear, rootWindowID, b, 0, 120, 50, 10, 10, 1 << 8, notifyUngrab, flags})
		} else {
			// Uncovering the parent causes a single normal crossing.
			requireCrossings(t, events,
				crossingEvent{evLeaveNotify, notifyAncestor, rootWindowID, a, 0, 40, 50, 10, 10, 1 << 8, notifyNormal, flags},
				crossingEvent{evEnterNotify, notifyInferior, rootWindowID, top, 0, 40, 50, 20, 20, 1 << 8, notifyNormal, flags})
		}
		s.SendPointer(top, 100, 20, 0)
		s.SendPointer(top, 100, 20, 1)
		s.SendPointer(top, 100, 20, 0)
		requireDragEvents(t, c.syncSkippingEvents(),
			dragEvent{evButtonRelease, 1, b, 10, 10, 120, 50, 1 << 8},
			dragEvent{evButtonPress, 1, b, 10, 10, 120, 50, 0},
			dragEvent{evButtonRelease, 1, b, 10, 10, 120, 50, 1 << 8})
	}
}
