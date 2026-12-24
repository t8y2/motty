package x11

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func TestMotifHintsUndecoratedAndMoveResizeRequest(t *testing.T) {
	events := make(chan Event, 16)
	server := NewServer(Options{Notify: func(event Event) { events <- event }})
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
	if prefix[0] != 1 {
		t.Fatalf("setup status = %d", prefix[0])
	}
	body := make([]byte, int(binary.LittleEndian.Uint16(prefix[6:]))*4)
	if _, err := io.ReadFull(clientSide, body); err != nil {
		t.Fatal(err)
	}
	c.base = binary.LittleEndian.Uint32(body[4:])
	t.Cleanup(func() {
		clientSide.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	})

	id := c.base | 1
	c.createTestWindow(id, 20, 30, 100, 50, 0, 0)
	motif := c.internExisting("_MOTIF_WM_HINTS")

	setHints := func(flags, decorations uint32) {
		var p []byte
		put32(&p, id)
		put32(&p, motif)
		put32(&p, motif)
		p = append(p, 32, 0, 0, 0)
		put32(&p, 5)
		put32(&p, flags)
		put32(&p, 0)
		put32(&p, decorations)
		put32(&p, 0)
		put32(&p, 0)
		c.send(opChangeProperty, 0, p)
		c.sync()
	}

	// Without hints the presenter keeps the decorations it draws.
	if info, ok := server.WindowInfo(id); !ok || info.Undecorated {
		t.Fatalf("window info without motif hints = %+v ok=%v", info, ok)
	}
	// MWM_HINTS_DECORATIONS with no decoration bits: the client draws its own
	// title bar.
	setHints(2, 0)
	if info, ok := server.WindowInfo(id); !ok || !info.Undecorated {
		t.Fatalf("window info with undecorated motif hints = %+v ok=%v", info, ok)
	}
	// Flags without MWM_HINTS_DECORATIONS leave the hint to the default.
	setHints(0, 0)
	if info, ok := server.WindowInfo(id); !ok || info.Undecorated {
		t.Fatalf("window info with flags=0 motif hints = %+v ok=%v", info, ok)
	}

	c.mapTestWindow(id)
	select {
	case event := <-events:
		if event.Kind != EventMapped || event.Window != id {
			t.Fatalf("first event = %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no mapped event")
	}

	// _NET_WM_MOVERESIZE goes to the root window with the pointer position,
	// direction, button and source as data.l[0..4].
	moveResize := c.internExisting("_NET_WM_MOVERESIZE")
	sendMoveResize := func(direction uint32) {
		var p []byte
		put32(&p, rootWindowID)
		put32(&p, 0)
		ev := make([]byte, 32)
		ev[0] = evClientMessage
		ev[1] = 32
		binary.LittleEndian.PutUint32(ev[4:], id)
		binary.LittleEndian.PutUint32(ev[8:], moveResize)
		binary.LittleEndian.PutUint32(ev[12:], 100)
		binary.LittleEndian.PutUint32(ev[16:], 200)
		binary.LittleEndian.PutUint32(ev[20:], direction)
		binary.LittleEndian.PutUint32(ev[24:], 1)
		binary.LittleEndian.PutUint32(ev[28:], 1)
		p = append(p, ev...)
		c.send(opSendEvent, 0, p)
		c.sync()
	}
	nextResize := func() Event {
		t.Helper()
		for {
			select {
			case event := <-events:
				if event.Kind == EventMoveResize {
					return event
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no move/resize event")
			}
		}
	}
	sendMoveResize(8)
	if event := nextResize(); event.Window != id || event.Direction != MoveResizeMove {
		t.Fatalf("move event = %+v", event)
	}
	sendMoveResize(3)
	if event := nextResize(); event.Window != id || event.Direction != 3 {
		t.Fatalf("resize event = %+v", event)
	}
	// A direction the server does not offer, such as a keyboard move, is ignored.
	sendMoveResize(9)
	select {
	case event := <-events:
		if event.Kind == EventMoveResize {
			t.Fatalf("unexpected move/resize event = %+v", event)
		}
	case <-time.After(50 * time.Millisecond):
	}
}
