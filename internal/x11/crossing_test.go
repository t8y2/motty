package x11

import (
	"encoding/binary"
	"testing"
)

type crossingEvent struct {
	typ                 byte
	detail              byte
	root, window, child uint32
	rootX, rootY, x, y  int16
	state               uint16
	mode, flags         byte
}

func parseCrossing(ev []byte) crossingEvent {
	return crossingEvent{
		typ:    ev[0],
		detail: ev[1],
		root:   binary.LittleEndian.Uint32(ev[8:]),
		window: binary.LittleEndian.Uint32(ev[12:]),
		child:  binary.LittleEndian.Uint32(ev[16:]),
		rootX:  int16(binary.LittleEndian.Uint16(ev[20:])),
		rootY:  int16(binary.LittleEndian.Uint16(ev[22:])),
		x:      int16(binary.LittleEndian.Uint16(ev[24:])),
		y:      int16(binary.LittleEndian.Uint16(ev[26:])),
		state:  binary.LittleEndian.Uint16(ev[28:]),
		mode:   ev[30],
		flags:  ev[31],
	}
}

func (c *testClient) createChildWindow(id, parent uint32, x, y, w, h int, mask uint32) {
	c.t.Helper()
	var payload []byte
	put32(&payload, id)
	put32(&payload, parent)
	put16(&payload, uint16(int16(x)))
	put16(&payload, uint16(int16(y)))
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

func filterEvents(events [][]byte, types ...byte) [][]byte {
	var out [][]byte
	for _, ev := range events {
		for _, typ := range types {
			if ev[0] == typ {
				out = append(out, ev)
				break
			}
		}
	}
	return out
}

func requireCrossings(t *testing.T, events [][]byte, want ...crossingEvent) {
	t.Helper()
	got := filterEvents(events, evEnterNotify, evLeaveNotify)
	if len(got) != len(want) {
		t.Fatalf("got %d crossing events, want %d", len(got), len(want))
	}
	for i, w := range want {
		g := parseCrossing(got[i])
		if g != w {
			t.Fatalf("crossing %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestPointerCrossingEventsFollowWindowTree(t *testing.T) {
	server, c := startTestServer(t)
	const mask = maskEnterWindow | maskLeaveWindow | maskPointerMotion
	top := c.base | 1
	child := c.base | 2
	sibling := c.base | 3
	c.createWindow(top, 0, 0, 200, 200, mask)
	c.mapTestWindow(top)
	c.createChildWindow(child, top, 10, 10, 50, 50, mask)
	c.mapTestWindow(child)
	c.sync()

	const focusFlags = crossingFlagSameScreen | crossingFlagFocus
	// Jumping from the root straight into the child crosses the top-level
	// with the Virtual detail and enters the child as its ancestor's inferior.
	server.SendPointer(top, 20, 20, 0)
	requireCrossings(t, c.syncSkippingEvents(),
		crossingEvent{typ: evEnterNotify, detail: notifyVirtual, root: rootWindowID, window: top, child: child,
			rootX: 20, rootY: 20, x: 20, y: 20, mode: notifyNormal, flags: focusFlags},
		crossingEvent{typ: evEnterNotify, detail: notifyAncestor, root: rootWindowID, window: child,
			rootX: 20, rootY: 20, x: 10, y: 10, mode: notifyNormal, flags: focusFlags},
	)

	// Moving from the child back to its parent leaves the child as an
	// ancestor and enters the parent as an inferior.
	server.SendPointer(top, 20, 70, 0)
	requireCrossings(t, c.syncSkippingEvents(),
		crossingEvent{typ: evLeaveNotify, detail: notifyAncestor, root: rootWindowID, window: child,
			rootX: 20, rootY: 70, x: 10, y: 60, mode: notifyNormal, flags: focusFlags},
		crossingEvent{typ: evEnterNotify, detail: notifyInferior, root: rootWindowID, window: top,
			rootX: 20, rootY: 70, x: 20, y: 70, mode: notifyNormal, flags: focusFlags},
	)

	// Mapping a sibling under the stationary pointer enters it.
	server.SendPointer(top, 80, 80, 0)
	c.syncSkippingEvents()
	c.createChildWindow(sibling, top, 60, 60, 50, 50, mask)
	c.mapTestWindow(sibling)
	requireCrossings(t, c.syncSkippingEvents(),
		crossingEvent{typ: evLeaveNotify, detail: notifyInferior, root: rootWindowID, window: top,
			rootX: 80, rootY: 80, x: 80, y: 80, mode: notifyNormal, flags: focusFlags},
		crossingEvent{typ: evEnterNotify, detail: notifyAncestor, root: rootWindowID, window: sibling,
			rootX: 80, rootY: 80, x: 20, y: 20, mode: notifyNormal, flags: focusFlags},
	)

	// Moving between siblings is nonlinear on both sides.
	server.SendPointer(top, 15, 15, 0)
	requireCrossings(t, c.syncSkippingEvents(),
		crossingEvent{typ: evLeaveNotify, detail: notifyNonlinear, root: rootWindowID, window: sibling,
			rootX: 15, rootY: 15, x: -45, y: -45, mode: notifyNormal, flags: focusFlags},
		crossingEvent{typ: evEnterNotify, detail: notifyNonlinear, root: rootWindowID, window: child,
			rootX: 15, rootY: 15, x: 5, y: 5, mode: notifyNormal, flags: focusFlags},
	)

	// Leaving the content window returns the pointer to the root; the parent
	// sees the leave as a virtual crossing with the child that held the pointer.
	server.SendPointerLeave(top)
	requireCrossings(t, c.syncSkippingEvents(),
		crossingEvent{typ: evLeaveNotify, detail: notifyAncestor, root: rootWindowID, window: child,
			rootX: 15, rootY: 15, x: 5, y: 5, mode: notifyNormal, flags: focusFlags},
		crossingEvent{typ: evLeaveNotify, detail: notifyVirtual, root: rootWindowID, window: top, child: child,
			rootX: 15, rootY: 15, x: 15, y: 15, mode: notifyNormal, flags: focusFlags},
	)
}

func TestPointerCrossingOnUnmapMapAndDestroy(t *testing.T) {
	server, c := startTestServer(t)
	const mask = maskEnterWindow | maskLeaveWindow | maskPointerMotion
	top := c.base | 1
	child := c.base | 2
	c.createWindow(top, 0, 0, 200, 200, mask)
	c.mapTestWindow(top)
	c.createChildWindow(child, top, 10, 10, 50, 50, mask)
	c.mapTestWindow(child)
	c.sync()
	server.SendPointer(top, 20, 20, 0)
	c.syncSkippingEvents()

	const focusFlags = crossingFlagSameScreen | crossingFlagFocus
	// Unmapping the child under the pointer moves it back to the parent.
	c.send(opUnmapWindow, 0, func() []byte { var b []byte; put32(&b, child); return b }())
	requireCrossings(t, c.syncSkippingEvents(),
		crossingEvent{typ: evLeaveNotify, detail: notifyAncestor, root: rootWindowID, window: child,
			rootX: 20, rootY: 20, x: 10, y: 10, mode: notifyNormal, flags: focusFlags},
		crossingEvent{typ: evEnterNotify, detail: notifyInferior, root: rootWindowID, window: top,
			rootX: 20, rootY: 20, x: 20, y: 20, mode: notifyNormal, flags: focusFlags},
	)

	// Mapping it again under the pointer enters it once more.
	c.mapTestWindow(child)
	requireCrossings(t, c.syncSkippingEvents(),
		crossingEvent{typ: evLeaveNotify, detail: notifyInferior, root: rootWindowID, window: top,
			rootX: 20, rootY: 20, x: 20, y: 20, mode: notifyNormal, flags: focusFlags},
		crossingEvent{typ: evEnterNotify, detail: notifyAncestor, root: rootWindowID, window: child,
			rootX: 20, rootY: 20, x: 10, y: 10, mode: notifyNormal, flags: focusFlags},
	)

	// Destroying it under the pointer sends LeaveNotify before DestroyNotify.
	c.send(opDestroyWindow, 0, func() []byte { var b []byte; put32(&b, child); return b }())
	events := c.syncSkippingEvents()
	requireCrossings(t, events,
		crossingEvent{typ: evLeaveNotify, detail: notifyAncestor, root: rootWindowID, window: child,
			rootX: 20, rootY: 20, x: 10, y: 10, mode: notifyNormal, flags: focusFlags},
		crossingEvent{typ: evEnterNotify, detail: notifyInferior, root: rootWindowID, window: top,
			rootX: 20, rootY: 20, x: 20, y: 20, mode: notifyNormal, flags: focusFlags},
	)
	// The child selected only enter/leave, so no DestroyNotify is expected.
	if got := filterEvents(events, evDestroyNotify); len(got) != 0 {
		t.Fatalf("unexpected DestroyNotify events: %d", len(got))
	}
}

func TestQueryPointerReportsPointerChain(t *testing.T) {
	server, c := startTestServer(t)
	top := c.base | 1
	child := c.base | 2
	c.createWindow(top, 0, 0, 200, 200, maskPointerMotion)
	c.mapTestWindow(top)
	c.createChildWindow(child, top, 10, 10, 50, 50, 0)
	c.mapTestWindow(child)
	c.sync()
	server.SendPointer(top, 20, 20, 1)
	c.syncSkippingEvents()

	query := func(id uint32) []byte {
		var payload []byte
		put32(&payload, id)
		c.send(opQueryPointer, 0, payload)
		reply, _ := c.replySkipEvents()
		return reply
	}
	check := func(name string, reply []byte, wantChild uint32, wantX, wantY int16) {
		t.Helper()
		if reply[1] != 1 {
			t.Fatalf("%s: sameScreen = %d, want 1", name, reply[1])
		}
		if got := binary.LittleEndian.Uint32(reply[8:]); got != rootWindowID {
			t.Fatalf("%s: root = %#x, want %#x", name, got, rootWindowID)
		}
		if got := binary.LittleEndian.Uint32(reply[12:]); got != wantChild {
			t.Fatalf("%s: child = %#x, want %#x", name, got, wantChild)
		}
		if x, y := int16(binary.LittleEndian.Uint16(reply[16:])), int16(binary.LittleEndian.Uint16(reply[18:])); x != 20 || y != 20 {
			t.Fatalf("%s: root coords = %d,%d, want 20,20", name, x, y)
		}
		if x, y := int16(binary.LittleEndian.Uint16(reply[20:])), int16(binary.LittleEndian.Uint16(reply[22:])); x != wantX || y != wantY {
			t.Fatalf("%s: window coords = %d,%d, want %d,%d", name, x, y, wantX, wantY)
		}
		if got := binary.LittleEndian.Uint16(reply[24:]); got&(1<<8) == 0 {
			t.Fatalf("%s: button mask = %#x, want Button1Mask set", name, got)
		}
	}

	rootReply := query(rootWindowID)
	frameID := binary.LittleEndian.Uint32(rootReply[12:])
	if frameID == 0 || frameID == top || frameID == child {
		t.Fatalf("root child = %#x, want the top-level's immediate child", frameID)
	}
	check("root", rootReply, frameID, 20, 20)
	check("frame", query(frameID), top, 20, 20)
	check("top", query(top), child, 20, 20)
	check("child", query(child), 0, 10, 10)
}

func TestSendWheelEntersWindowBeforeWheelButtons(t *testing.T) {
	server, c := startTestServer(t)
	const mask = maskEnterWindow | maskLeaveWindow | maskButtonPress | maskButtonRelease
	top := c.base | 1
	c.createWindow(top, 0, 0, 200, 200, mask)
	c.mapTestWindow(top)
	c.sync()

	server.SendWheel(top, 30, 40, 0, 1, 0)
	events := c.syncSkippingEvents()
	if len(events) < 3 {
		t.Fatalf("got %d events, want enter, press and release", len(events))
	}
	enter := parseCrossing(events[0])
	if enter.typ != evEnterNotify || enter.detail != notifyAncestor || enter.window != top ||
		enter.rootX != 30 || enter.rootY != 40 || enter.x != 30 || enter.y != 40 {
		t.Fatalf("first event = %+v, want EnterNotify on the top-level at 30,40", enter)
	}
	if events[1][0] != evButtonPress || events[1][1] != 5 {
		t.Fatalf("second event type=%d detail=%d, want ButtonPress 5", events[1][0], events[1][1])
	}
	if events[2][0] != evButtonRelease || events[2][1] != 5 {
		t.Fatalf("third event type=%d detail=%d, want ButtonRelease 5", events[2][0], events[2][1])
	}
}
