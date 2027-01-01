package x11

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

type testClient struct {
	t    *testing.T
	conn net.Conn
	base uint32
	mask uint32
}

func startTestServer(t *testing.T) (*Server, *testClient) {
	t.Helper()
	server := NewServer(Options{})
	t.Cleanup(server.Close)
	return server, connectTestClient(t, server)
}

func connectTestClient(t *testing.T, server *Server) *testClient {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	setup := []byte{'l', 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	done := make(chan struct{})
	go func() {
		_ = server.Serve(setup, serverSide)
		close(done)
	}()
	c := &testClient{t: t, conn: clientSide}
	// Read setup success reply.
	prefix := make([]byte, 8)
	if _, err := io.ReadFull(clientSide, prefix); err != nil {
		t.Fatal(err)
	}
	if prefix[0] != 1 {
		t.Fatalf("setup status = %d", prefix[0])
	}
	length := int(binary.LittleEndian.Uint16(prefix[6:]))
	body := make([]byte, length*4)
	if _, err := io.ReadFull(clientSide, body); err != nil {
		t.Fatal(err)
	}
	order := binary.LittleEndian
	c.base = order.Uint32(body[4:])
	c.mask = order.Uint32(body[8:])
	t.Cleanup(func() {
		clientSide.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	})
	return c
}

func (c *testClient) send(opcode, data byte, payload []byte) {
	c.t.Helper()
	total := 4 + len(payload)
	padded := (total + 3) &^ 3
	buf := make([]byte, padded)
	buf[0] = opcode
	buf[1] = data
	binary.LittleEndian.PutUint16(buf[2:], uint16(padded/4))
	copy(buf[4:], payload)
	if _, err := c.conn.Write(buf); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testClient) read(n int) []byte {
	c.t.Helper()
	buf := make([]byte, n)
	_ = c.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(c.conn, buf); err != nil {
		c.t.Fatal(err)
	}
	return buf
}

func (c *testClient) reply() []byte {
	c.t.Helper()
	head := c.read(32)
	if head[0] == 0 {
		c.t.Fatalf("unexpected error %d", head[1])
	}
	length := int(binary.LittleEndian.Uint32(head[4:]))
	if length == 0 {
		return head
	}
	return append(head, c.read(length*4)...)
}

func put16(b *[]byte, v uint16) {
	var x [2]byte
	binary.LittleEndian.PutUint16(x[:], v)
	*b = append(*b, x[:]...)
}

func put32(b *[]byte, v uint32) {
	var x [4]byte
	binary.LittleEndian.PutUint32(x[:], v)
	*b = append(*b, x[:]...)
}

func TestHandshakeAndWindowDrawing(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	var payload []byte
	put32(&payload, id)
	put32(&payload, rootWindowID)
	put16(&payload, 10)
	put16(&payload, 20)
	put16(&payload, 100)
	put16(&payload, 50)
	put16(&payload, 0) // border
	put16(&payload, 1) // InputOutput
	put32(&payload, 0) // visual CopyFromParent
	put32(&payload, cwBackPixel)
	put32(&payload, 0x0000ff)
	c.send(opCreateWindow, 0, payload)

	// Map the window.
	payload = nil
	put32(&payload, id)
	c.send(opMapWindow, 0, payload)

	// GC and fill.
	gc := c.base | 2
	payload = nil
	put32(&payload, gc)
	put32(&payload, id)
	put32(&payload, 0)
	c.send(opCreateGC, 0, payload)
	payload = nil
	put32(&payload, gc)
	put32(&payload, gcForeground)
	put32(&payload, 0x00ff00)
	c.send(opChangeGC, 0, payload)
	payload = nil
	put32(&payload, id)
	put32(&payload, gc)
	put16(&payload, 10)
	put16(&payload, 10)
	put16(&payload, 20)
	put16(&payload, 10)
	c.send(opPolyFillRectangle, 0, payload)

	// Name the window.
	atom := []byte("WM_NAME")
	payload = nil
	put32(&payload, id)
	put32(&payload, atomWMName)
	put32(&payload, atomString)
	payload = append(payload, 8, 0, 0, 0)
	put32(&payload, uint32(len(atom)))
	payload = append(payload, atom...)
	c.send(opChangeProperty, 0, payload)

	// Wait for the update event and present.
	deadline := time.Now().Add(time.Second)
	for {
		info, ok := server.WindowInfo(id)
		if ok && info.Title == "WM_NAME" && info.Width == 100 && info.Height == 50 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("window info = %+v, ok=%v", info, ok)
		}
		time.Sleep(5 * time.Millisecond)
	}
	var surface testPresenter
	deadline = time.Now().Add(time.Second)
	for {
		if _, ok := server.PresentWindow(id, &surface, nil); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no picture presented")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Pixel at (15, 15) should be green; at (0, 0) blue background.
	pixel := func(x, y int) (byte, byte, byte) {
		off := (y*surface.w + x) * 4
		return surface.pix[off], surface.pix[off+1], surface.pix[off+2]
	}
	if b, g, r := pixel(15, 15); b != 0 || g != 255 || r != 0 {
		t.Fatalf("filled pixel = %d,%d,%d", r, g, b)
	}
	if b, g, r := pixel(0, 0); b != 255 || g != 0 || r != 0 {
		t.Fatalf("background pixel = %d,%d,%d", r, g, b)
	}
}

type testPresenter struct {
	w, h    int
	pix     []byte
	updates int
}

func (p *testPresenter) Resize(w, h int) {
	p.w, p.h = w, h
	p.pix = make([]byte, w*h*4)
}

func (p *testPresenter) Update(x, y, w, h int, pix []byte, stride int) {
	p.updates++
	for row := 0; row < h; row++ {
		copy(p.pix[((y+row)*p.w+x)*4:], pix[row*stride:row*stride+w*4])
	}
}

func TestWindowCloseSendsClientMessage(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	var payload []byte
	put32(&payload, id)
	put32(&payload, rootWindowID)
	put16(&payload, 0)
	put16(&payload, 0)
	put16(&payload, 10)
	put16(&payload, 10)
	put16(&payload, 0)
	put16(&payload, 1)
	put32(&payload, 0)
	put32(&payload, 0)
	c.send(opCreateWindow, 0, payload)
	payload = nil
	put32(&payload, id)
	c.send(opMapWindow, 0, payload)

	// Advertise WM_DELETE_WINDOW through WM_PROTOCOLS.
	protocolsName := []byte("WM_PROTOCOLS")
	payload = nil
	put16(&payload, uint16(len(protocolsName)))
	put16(&payload, 0)
	payload = append(payload, protocolsName...)
	c.send(opInternAtom, 0, payload)
	protocolsAtom := binary.LittleEndian.Uint32(c.reply()[8:])
	deleteName := []byte("WM_DELETE_WINDOW")
	payload = nil
	put16(&payload, uint16(len(deleteName)))
	put16(&payload, 0)
	payload = append(payload, deleteName...)
	c.send(opInternAtom, 0, payload)
	deleteAtom := binary.LittleEndian.Uint32(c.reply()[8:])
	payload = nil
	put32(&payload, id)
	put32(&payload, protocolsAtom)
	put32(&payload, atomAtom)
	payload = append(payload, 32, 0, 0, 0)
	put32(&payload, 1)
	put32(&payload, deleteAtom)
	c.send(opChangeProperty, 0, payload)

	deadline := time.Now().Add(time.Second)
	for {
		if info, ok := server.WindowInfo(id); ok && info.CanDelete {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("window did not advertise delete protocol")
		}
		time.Sleep(5 * time.Millisecond)
	}
	server.CloseWindow(id)
	ev := c.read(32)
	if ev[0] != evClientMessage || ev[1] != 32 {
		t.Fatalf("event type=%d format=%d", ev[0], ev[1])
	}
	if binary.LittleEndian.Uint32(ev[8:]) != protocolsAtom {
		t.Fatalf("message type atom = %d", binary.LittleEndian.Uint32(ev[8:]))
	}
	if binary.LittleEndian.Uint32(ev[12:]) != deleteAtom {
		t.Fatalf("first data = %d", binary.LittleEndian.Uint32(ev[12:]))
	}
	if binary.LittleEndian.Uint32(ev[16:]) == 0 {
		t.Fatalf("WM_DELETE_WINDOW timestamp = 0, want non-zero server time")
	}
}

func TestFailedHandshakeEncodesReasonAndWordLength(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mark  byte
		order binary.ByteOrder
	}{
		{name: "little-endian", mark: 'l', order: binary.LittleEndian},
		{name: "big-endian", mark: 'B', order: binary.BigEndian},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := NewServer(Options{})
			defer server.Close()
			clientSide, serverSide := net.Pipe()
			defer clientSide.Close()

			setup := make([]byte, 12)
			setup[0] = tc.mark
			tc.order.PutUint16(setup[2:], 10) // unsupported major version
			done := make(chan struct{})
			go func() {
				_ = server.Serve(setup, serverSide)
				close(done)
			}()

			_ = clientSide.SetReadDeadline(time.Now().Add(2 * time.Second))
			var prefix [8]byte
			if _, err := io.ReadFull(clientSide, prefix[:]); err != nil {
				t.Fatalf("read prefix: %v", err)
			}
			if prefix[0] != 0 {
				t.Fatalf("status = %d, want 0", prefix[0])
			}
			const wantReason = "unsupported protocol version"
			if int(prefix[1]) != len(wantReason) {
				t.Fatalf("reason length = %d, want %d", prefix[1], len(wantReason))
			}
			wantWords := pad4(len(wantReason)) / 4
			gotWords := int(tc.order.Uint16(prefix[6:8]))
			if gotWords != wantWords {
				t.Fatalf("additional data length = %d words, want %d", gotWords, wantWords)
			}
			body := make([]byte, gotWords*4)
			if _, err := io.ReadFull(clientSide, body); err != nil {
				t.Fatalf("read reason body: %v", err)
			}
			if got := string(body[:prefix[1]]); got != wantReason {
				t.Fatalf("reason = %q, want %q", got, wantReason)
			}
			clientSide.Close()
			<-done
		})
	}
}
