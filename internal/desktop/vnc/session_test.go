package vnc

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/rfb"
)

// fakeServer speaks the part of RFB 3.8 (no security) a Session needs, and
// records the client's messages.
func fakeServer(t *testing.T, conn net.Conn) {
	t.Helper()
	fakeServerWithBanner(t, conn, "RFB 003.008\n")
}

func fakeServerWithBanner(t *testing.T, conn net.Conn, banner string) {
	t.Helper()
	conn.Write([]byte(banner))
	io.ReadFull(conn, make([]byte, 12))
	conn.Write([]byte{1, 1})
	io.ReadFull(conn, make([]byte, 1))
	conn.Write([]byte{0, 0, 0, 0})
	io.ReadFull(conn, make([]byte, 1))
	init := []byte{0, 4, 0, 2}
	init = append(init, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 4)
	conn.Write(append(init, "demo"...))
	io.ReadFull(conn, make([]byte, 20+4+4*len(rfb.DefaultEncodings))) // pixel format and the encodings
}

func open(t *testing.T, opts desktop.Options) (*Session, net.Conn) {
	t.Helper()
	return openWithBanner(t, opts, "RFB 003.008\n")
}

func openWithBanner(t *testing.T, opts desktop.Options, banner string) (*Session, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	clientSide, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	serverSide, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clientSide.Close(); serverSide.Close() })
	handshake := make(chan struct{})
	go func() {
		defer close(handshake)
		fakeServerWithBanner(t, serverSide, banner)
	}()
	session, err := Open(context.Background(), func(context.Context, string, string) (net.Conn, error) { return clientSide, nil }, "x:5900", opts)
	if err != nil {
		t.Fatal(err)
	}
	// The caller reads the connection next: the fake server has to be done
	// with the pixel format and the encodings first, or the two readers split
	// those bytes between them and the caller reads a SetPixelFormat as the
	// message it waits for.
	select {
	case <-handshake:
	case <-time.After(5 * time.Second):
		t.Fatal("the fake server did not finish the handshake")
	}
	return session, serverSide
}

func TestSessionPresentsTheServersPictureAndSendsInput(t *testing.T) {
	woken := make(chan struct{}, 8)
	session, server := open(t, desktop.Options{Notify: func() { woken <- struct{}{} }, Clipboard: true, Encrypted: true})
	defer session.Close()
	if info := session.Info(); info.Protocol != "VNC" || info.Name != "demo" || !info.Encrypted {
		t.Fatalf("info = %+v", info)
	}
	if info := session.Info(); info.ProtocolEncrypted || info.Security != "None" || info.Authentication != "none" ||
		info.SecurityTypes != "None" || info.SecuritySubtypes != "" || info.Cipher != "" || info.TLSVersion != "" {
		t.Fatalf("SSH protection was confused with protocol encryption: %+v", info)
	}
	io.ReadFull(server, make([]byte, 10)) // the first update request
	// A 4x2 raw rectangle of one color, a bell and a clipboard.
	update := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 2, 0, 0, 0, 0}
	update = append(update, bytes.Repeat([]byte{10, 20, 30, 0}, 8)...)
	server.Write(update)
	server.Write([]byte{2})
	server.Write([]byte{3, 0, 0, 0, 0, 0, 0, 2, 'o', 'k'})
	io.ReadFull(server, make([]byte, 10)) // the next request, after the update
	deadline := time.After(5 * time.Second)
	for {
		if text, ok := session.RemoteClipboard(); ok {
			if text != "ok" {
				t.Fatalf("clipboard = %q", text)
			}
			break
		}
		select {
		case <-woken:
		case <-deadline:
			t.Fatal("no clipboard")
		}
	}
	var shown struct {
		w, h int
		pix  []byte
	}
	if !session.Present(presenter{func(w, h int) { shown.w, shown.h, shown.pix = w, h, make([]byte, w*h*4) }, func(x, y, w, h int, pix []byte, stride int) {
		for row := 0; row < h; row++ {
			copy(shown.pix[((y+row)*shown.w+x)*4:], pix[row*stride:][:w*4])
		}
	}}) || shown.w != 4 || shown.h != 2 || !bytes.Equal(shown.pix[:3], []byte{10, 20, 30}) {
		t.Fatalf("picture = %+v", shown)
	}
	if session.Bells() != 1 || session.Bells() != 0 {
		t.Fatal("bell count")
	}

	// Input: a wheel notch is a press and a release of the wheel button, a typed
	// character a key down and up of its keysym.
	go func() {
		session.SendWheel(3, 4, desktop.Wheel{Y: 1}, desktop.ButtonLeft)
		session.SendText("é€")
		session.SendKey(desktop.KeyEvent{Key: desktop.KeyF2, Down: true})
	}()
	read := func(n int) []byte {
		buffer := make([]byte, n)
		server.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(server, buffer); err != nil {
			t.Fatal(err)
		}
		return buffer
	}
	if got := read(12); !bytes.Equal(got, []byte{5, 1 | 16, 0, 3, 0, 4, 5, 1, 0, 3, 0, 4}) {
		t.Fatalf("wheel = %v", got)
	}
	keys := read(32)
	keysym := func(message []byte) (down bool, sym uint32) {
		return message[1] == 1, binary.BigEndian.Uint32(message[4:])
	}
	for index, want := range []struct {
		down bool
		sym  uint32
	}{{true, 0xe9}, {false, 0xe9}, {true, 0x010020ac}, {false, 0x010020ac}} {
		if down, sym := keysym(keys[index*8:]); down != want.down || sym != want.sym {
			t.Fatalf("key %d = %v %x, want %v %x", index, down, sym, want.down, want.sym)
		}
	}
	if down, sym := keysym(read(8)); !down || sym != 0xffbf {
		t.Fatalf("F2 = %v %x", down, sym)
	}

	session.Close()
	select {
	case <-session.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not end the session")
	}
	if err := session.Err(); err != nil {
		t.Fatalf("a requested close reported %v", err)
	}
}

type presenter struct {
	resize func(w, h int)
	update func(x, y, w, h int, pix []byte, stride int)
}

func (p presenter) Resize(w, h int) { p.resize(w, h) }
func (p presenter) Update(x, y, w, h int, pix []byte, stride int) {
	p.update(x, y, w, h, pix, stride)
}

func TestClipboardStaysLocalUnlessAllowed(t *testing.T) {
	session, server := open(t, desktop.Options{})
	defer session.Close()
	io.ReadFull(server, make([]byte, 10))
	server.Write([]byte{3, 0, 0, 0, 0, 0, 0, 2, 'o', 'k'})
	if err := session.SetClipboard("secret"); err != nil {
		t.Fatal(err)
	}
	// Nothing was sent: the next thing the server reads is the key we send now.
	go session.SendKey(desktop.KeyEvent{Rune: 'a', Down: true})
	server.SetReadDeadline(time.Now().Add(5 * time.Second))
	message := make([]byte, 8)
	if _, err := io.ReadFull(server, message); err != nil || message[0] != 4 {
		t.Fatalf("expected the key message, got %v (%v)", message, err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, ok := session.RemoteClipboard(); ok {
		t.Fatal("the server's clipboard was kept although the host does not allow it")
	}
}

func TestServerHangupEndsTheSessionWithAnError(t *testing.T) {
	session, server := open(t, desktop.Options{})
	io.ReadFull(server, make([]byte, 10))
	server.Close()
	select {
	case <-session.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("hangup not noticed")
	}
	if session.Err() == nil {
		t.Fatal("a dropped connection must report why")
	}
}

// A host's color depth and encoding preference are what the server is asked
// for in the first messages after ServerInit.
func TestSessionAsksTheServerForTheHostsQuality(t *testing.T) {
	for _, test := range []struct {
		opts     desktop.Options
		bits     byte
		encoding int32
	}{
		{desktop.Options{}, 32, 16},
		{desktop.Options{ColorDepth: 16, Encoding: desktop.EncodingRaw}, 16, 0},
		{desktop.Options{ColorDepth: 8, Encoding: desktop.EncodingHextile}, 8, 5},
		{desktop.Options{ColorDepth: 24}, 32, 16}, // not a VNC format: the default
	} {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		type asked struct {
			bits     byte
			encoding int32
		}
		got := make(chan asked, 1)
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			conn.Write([]byte("RFB 003.008\n"))
			io.ReadFull(conn, make([]byte, 12))
			conn.Write([]byte{1, 1})
			io.ReadFull(conn, make([]byte, 1))
			conn.Write([]byte{0, 0, 0, 0})
			io.ReadFull(conn, make([]byte, 1))
			init := []byte{0, 4, 0, 2, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 4}
			conn.Write(append(init, "demo"...))
			format := make([]byte, 20)
			io.ReadFull(conn, format)
			header := make([]byte, 4)
			io.ReadFull(conn, header)
			first := make([]byte, 4)
			io.ReadFull(conn, first)
			got <- asked{format[4], int32(binary.BigEndian.Uint32(first))}
		}()
		session, err := Open(context.Background(), func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, listener.Addr().String())
		}, "x:5900", test.opts)
		if err != nil {
			t.Fatal(err)
		}
		if answer := <-got; answer.bits != test.bits || answer.encoding != test.encoding {
			t.Errorf("%+v asked for %d bits and encoding %d, want %d and %d", test.opts, answer.bits, answer.encoding, test.bits, test.encoding)
		}
		session.Close()
		listener.Close()
	}
}

func TestSessionFlushesOncePerUpdate(t *testing.T) {
	woken := make(chan struct{}, 16)
	session, server := open(t, desktop.Options{Notify: func() { woken <- struct{}{} }})
	defer session.Close()

	// Drain initial resize notify
	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no initial notify")
	}

	io.ReadFull(server, make([]byte, 10)) // the first update request

	// A single FramebufferUpdate with 3 rectangles
	update := []byte{0, 0, 0, 3}
	// Rect 1 (1x1 at 0,0)
	update = append(update, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0)
	update = append(update, 1, 2, 3, 0)
	// Rect 2 (1x1 at 1,0)
	update = append(update, 0, 1, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0)
	update = append(update, 4, 5, 6, 0)
	// Rect 3 (1x1 at 2,0)
	update = append(update, 0, 2, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0)
	update = append(update, 7, 8, 9, 0)

	server.Write(update)
	io.ReadFull(server, make([]byte, 10)) // the next request, after the update completes

	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no notify after update")
	}

	// Ensure there are no additional spurious wakes from individual rects
	select {
	case <-woken:
		t.Fatal("spurious wake from individual rectangle instead of single flush")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestSessionPointerSource(t *testing.T) {
	woken := make(chan struct{}, 16)
	session, server := open(t, desktop.Options{Notify: func() { woken <- struct{}{} }})
	defer session.Close()

	// Initial pointer shape is PointerSystem
	kind, shape, version := session.PointerShape()
	if kind != desktop.PointerSystem || version != 1 {
		t.Fatalf("initial pointer = %v, version %d; want PointerSystem, version 1", kind, version)
	}

	// Drain initial resize notify
	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no initial notify")
	}

	io.ReadFull(server, make([]byte, 10)) // first FramebufferUpdateRequest

	// Send cursor update: 2x2 cursor at hotspot (1, 0)
	// Encoding -239 (0xFFFFFF11)
	update := []byte{0, 0, 0, 1}
	// x=1, y=0, w=2, h=2, encoding=-239
	update = append(update, 0, 1, 0, 0, 0, 2, 0, 2, 0xff, 0xff, 0xff, 0x11)
	// 4 pixels (32-bit: B, G, R, pad)
	update = append(update,
		1, 2, 3, 0,
		0, 0, 0, 0,
		0, 0, 0, 0,
		4, 5, 6, 0,
	)
	// 2 mask bytes (stride = (2+7)/8 = 1 byte):
	// row 0: pixel 0 opaque, pixel 1 transparent -> 0x80
	// row 1: pixel 0 transparent, pixel 1 opaque -> 0x40
	update = append(update, 0x80, 0x40)

	server.Write(update)
	io.ReadFull(server, make([]byte, 10)) // request after update

	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no notify after cursor update")
	}

	kind, shape, version = session.PointerShape()
	if kind != desktop.PointerBitmap || version != 2 {
		t.Fatalf("pointer = %v, version %d; want PointerBitmap, version 2", kind, version)
	}
	if shape.Width != 2 || shape.Height != 2 || shape.HotX != 1 || shape.HotY != 0 {
		t.Fatalf("shape geometry = %dx%d at %d,%d; want 2x2 at 1,0", shape.Width, shape.Height, shape.HotX, shape.HotY)
	}
	wantBGRA := []byte{
		1, 2, 3, 255,
		0, 0, 0, 0,
		0, 0, 0, 0,
		4, 5, 6, 255,
	}
	if !bytes.Equal(shape.BGRA, wantBGRA) {
		t.Fatalf("shape BGRA = %v, want %v", shape.BGRA, wantBGRA)
	}

	// Send 0x0 cursor (hidden)
	hideUpdate := []byte{0, 0, 0, 1}
	hideUpdate = append(hideUpdate, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0x11)
	server.Write(hideUpdate)
	io.ReadFull(server, make([]byte, 10))

	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no notify after cursor hide")
	}

	kind, shape, version = session.PointerShape()
	if kind != desktop.PointerHidden || version != 3 {
		t.Fatalf("pointer = %v, version %d; want PointerHidden, version 3", kind, version)
	}

	session.Close()
	select {
	case <-session.Done():
	case <-time.After(time.Second):
		t.Fatal("session did not end after close")
	}
	kind, _, version = session.PointerShape()
	if kind != desktop.PointerSystem || version != 4 {
		t.Fatalf("pointer after close = %v, version %d; want PointerSystem, version 4", kind, version)
	}
}

// A server that sends no visible pointer, as x0vncserver can on a headless
// display, keeps the local pointer visible when the host asks for it.
func TestSessionShowLocalPointerWhenServerSendsNoVisibleCursor(t *testing.T) {
	woken := make(chan struct{}, 16)
	session, server := open(t, desktop.Options{Notify: func() { woken <- struct{}{} }, ShowLocalPointer: true})
	defer session.Close()

	kind, shape, version := session.PointerShape()
	if kind != desktop.PointerSystem || version != 1 {
		t.Fatalf("initial pointer = %v, version %d; want PointerSystem, version 1", kind, version)
	}
	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no initial notify")
	}
	io.ReadFull(server, make([]byte, 10)) // first FramebufferUpdateRequest

	// An empty 0x0 cursor.
	empty := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0x11}
	server.Write(empty)
	io.ReadFull(server, make([]byte, 10))
	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no notify after empty cursor")
	}
	kind, shape, version = session.PointerShape()
	if kind != desktop.PointerSystem || version != 2 || shape.Width != 0 {
		t.Fatalf("pointer after empty cursor = %v, shape %+v, version %d; want PointerSystem, zero shape, version 2", kind, shape, version)
	}

	// A 1x1 cursor whose pixel is transparent (mask 0).
	transparent := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0xff, 0xff, 0xff, 0x11, 1, 2, 3, 0, 0}
	server.Write(transparent)
	io.ReadFull(server, make([]byte, 10))
	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no notify after transparent cursor")
	}
	kind, shape, version = session.PointerShape()
	if kind != desktop.PointerSystem || version != 3 || shape.Width != 0 {
		t.Fatalf("pointer after transparent cursor = %v, shape %+v, version %d; want PointerSystem, zero shape, version 3", kind, shape, version)
	}

	// A cursor with an opaque pixel is still the server's own shape.
	visible := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0xff, 0xff, 0xff, 0x11, 4, 5, 6, 0, 0x80}
	server.Write(visible)
	io.ReadFull(server, make([]byte, 10))
	select {
	case <-woken:
	case <-time.After(time.Second):
		t.Fatal("no notify after visible cursor")
	}
	kind, shape, version = session.PointerShape()
	if kind != desktop.PointerBitmap || version != 4 || shape.Width != 1 || shape.Height != 1 || !bytes.Equal(shape.BGRA, []byte{4, 5, 6, 255}) {
		t.Fatalf("pointer after visible cursor = %v, shape %+v, version %d; want PointerBitmap 1x1 BGRA 4,5,6,255, version 4", kind, shape, version)
	}
}

func TestSessionSendPointerDeduplicates(t *testing.T) {
	session, server := open(t, desktop.Options{})
	defer session.Close()

	io.ReadFull(server, make([]byte, 10)) // first FramebufferUpdateRequest

	readPointerEvent := func() (x, y int, buttons uint8) {
		t.Helper()
		var msg [6]byte
		server.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := io.ReadFull(server, msg[:]); err != nil {
			t.Fatalf("read pointer event: %v", err)
		}
		if msg[0] != 5 {
			t.Fatalf("message type = %d, want 5 (PointerEvent)", msg[0])
		}
		return int(binary.BigEndian.Uint16(msg[2:])), int(binary.BigEndian.Uint16(msg[4:])), msg[1]
	}

	// 1. Send first pointer event
	if err := session.SendPointer(100, 200, desktop.ButtonLeft); err != nil {
		t.Fatal(err)
	}
	x, y, buttons := readPointerEvent()
	if x != 100 || y != 200 || buttons != 1 {
		t.Fatalf("pointer event = %d,%d, btn %d; want 100,200, btn 1", x, y, buttons)
	}

	// 2. Send same pointer event again -> should be deduplicated (no wire write)
	if err := session.SendPointer(100, 200, desktop.ButtonLeft); err != nil {
		t.Fatal(err)
	}
	server.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	var dummy [1]byte
	if _, err := server.Read(dummy[:]); err == nil {
		t.Fatal("expected no data on wire for duplicate pointer event")
	}

	// 3. Send moved coordinate
	if err := session.SendPointer(105, 200, desktop.ButtonLeft); err != nil {
		t.Fatal(err)
	}
	x, y, buttons = readPointerEvent()
	if x != 105 || y != 200 || buttons != 1 {
		t.Fatalf("pointer event = %d,%d, btn %d; want 105,200, btn 1", x, y, buttons)
	}

	// 4. Send button change
	if err := session.SendPointer(105, 200, 0); err != nil {
		t.Fatal(err)
	}
	x, y, buttons = readPointerEvent()
	if x != 105 || y != 200 || buttons != 0 {
		t.Fatalf("pointer event = %d,%d, btn %d; want 105,200, btn 0", x, y, buttons)
	}
}

// The status line's switch turns the exchange off without a new connection:
// what the server copied meanwhile is dropped, the local clipboard is not
// offered, and turning it on again takes the server's next copy.
func TestClipboardSharingCanBeTurnedOffAndOn(t *testing.T) {
	woken := make(chan struct{}, 64)
	session, server := open(t, desktop.Options{Notify: func() { woken <- struct{}{} }, Clipboard: true})
	defer session.Close()
	io.ReadFull(server, make([]byte, 10)) // the first update request

	waitBell := func() {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for session.Bells() == 0 {
			select {
			case <-woken:
			case <-deadline:
				t.Fatal("the bell was not read")
			}
		}
	}
	cut := []byte{3, 0, 0, 0, 0, 0, 0, 2, 'o', 'k'}

	// Off: a copy and the bell that follows it are read, and the copy is
	// dropped.
	session.SetClipboardSharing(false)
	server.Write(cut)
	server.Write([]byte{2})
	waitBell()
	if text, ok := session.RemoteClipboard(); ok {
		t.Fatalf("clipboard = %q although sharing was turned off", text)
	}

	// Nothing is sent either: the next client message is the key, not a cut
	// text.
	if err := session.SetClipboard("secret"); err != nil {
		t.Fatal(err)
	}
	go session.SendKey(desktop.KeyEvent{Rune: 'a', Down: true})
	server.SetReadDeadline(time.Now().Add(5 * time.Second))
	message := make([]byte, 8)
	if _, err := io.ReadFull(server, message); err != nil || message[0] != 4 {
		t.Fatalf("expected the key message, got %v (%v)", message, err)
	}

	// On again: the server's next copy arrives.
	session.SetClipboardSharing(true)
	server.Write(cut)
	deadline := time.After(5 * time.Second)
	for {
		if text, ok := session.RemoteClipboard(); ok {
			if text != "ok" {
				t.Fatalf("clipboard = %q", text)
			}
			break
		}
		select {
		case <-woken:
		case <-deadline:
			t.Fatal("no clipboard after sharing was turned on again")
		}
	}
	// A copy already delivered is dropped when sharing goes off, whether it was
	// read before or after the switch.
	server.Write(cut)
	session.SetClipboardSharing(true)
	session.SetClipboardSharing(false)
	server.Write([]byte{2})
	waitBell()
	if text, ok := session.RemoteClipboard(); ok {
		t.Fatalf("clipboard = %q after sharing was turned off again", text)
	}
}

func TestClipboardSharingCanWaitForTheNextCopy(t *testing.T) {
	session, server := open(t, desktop.Options{})
	defer session.Close()
	if err := server.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	read := func(n int) []byte {
		t.Helper()
		data := make([]byte, n)
		if _, err := io.ReadFull(server, data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	read(10) // first update request
	// ServerCutText with an eight-byte Extended Clipboard Caps message.
	caps := []byte{3, 0, 0, 0, 0xff, 0xff, 0xff, 0xf8, 0x1f, 0, 0, 1, 0, 0, 0, 0}
	if _, err := server.Write(caps); err != nil {
		t.Fatal(err)
	}
	if reply := read(16); reply[0] != 6 || reply[8]&1 == 0 {
		t.Fatalf("expected client capabilities, got %x", reply)
	}

	// The key is a barrier: a Peek before it would fetch an old copy
	// and overwrite the local clipboard the user is about to paste.
	session.mu.Lock()
	session.remote, session.hasText = "queued before protection", true
	session.mu.Unlock()
	desktop.SetClipboardSharing(session, true, true)
	if text, ok := session.RemoteClipboard(); ok {
		t.Fatalf("protection kept queued clipboard %q", text)
	}
	if err := session.SendKey(desktop.KeyEvent{Rune: 'x', Down: true}); err != nil {
		t.Fatal(err)
	}
	if key := read(8); key[0] != 4 || !session.clipboardShared() {
		t.Fatalf("protected resume sent %x, sharing %v", key, session.clipboardShared())
	}
	desktop.SetClipboardSharing(session, false, true)
	if session.clipboardShared() {
		t.Fatal("turning sharing off did not take effect")
	}
	desktop.SetClipboardSharing(session, true, false)
	if peek := read(12); peek[0] != 6 || binary.BigEndian.Uint32(peek[8:]) != 1<<26 {
		t.Fatalf("ordinary resume must still ask for the clipboard, got %x", peek)
	}
}

// mirrorPresenter is a Presenter that keeps the picture it was given.
type mirrorPresenter struct {
	width, height int
	pix           []byte
}

func (m *mirrorPresenter) Resize(width, height int) {
	m.width, m.height, m.pix = width, height, make([]byte, width*height*4)
}

func (m *mirrorPresenter) Update(x, y, width, height int, pix []byte, stride int) {
	for row := 0; row < height; row++ {
		copy(m.pix[((y+row)*m.width+x)*4:], pix[row*stride:][:width*4])
	}
}

// A server that describes its desktop as screens lets the session show one of
// them: the picture is that screen, the server is asked for that screen alone,
// and the pointer lands where the screen is on the desktop.
func TestServerScreensAndViewRegion(t *testing.T) {
	session, server := open(t, desktop.Options{})
	defer session.Close()
	read := func(n int) []byte {
		buffer := make([]byte, n)
		server.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(server, buffer); err != nil {
			t.Fatal(err)
		}
		return buffer
	}
	read(10) // the first request, for the whole 4x2 desktop
	// The server describes two 2x2 screens side by side (ExtendedDesktopSize, -308).
	layout := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 2, 0xff, 0xff, 0xfe, 0xcc}
	layout = append(layout, 2, 0, 0, 0)
	layout = append(layout, 0, 0, 0, 10, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 0)
	layout = append(layout, 0, 0, 0, 20, 0, 2, 0, 0, 0, 2, 0, 2, 0, 0, 0, 0)
	server.Write(layout)
	request := read(10)
	if request[1] != 1 || binary.BigEndian.Uint16(request[2:]) != 0 || binary.BigEndian.Uint16(request[4:]) != 0 ||
		binary.BigEndian.Uint16(request[6:]) != 4 || binary.BigEndian.Uint16(request[8:]) != 2 {
		t.Fatalf("request after the layout = %v, want an incremental one for the whole 4x2 desktop", request)
	}
	// The picture: the left screen is blue 1, the right one blue 2.
	raw := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 2, 0, 0, 0, 0}
	for row := 0; row < 2; row++ {
		for column := 0; column < 4; column++ {
			blue := byte(1)
			if column >= 2 {
				blue = 2
			}
			raw = append(raw, blue, 0, 0, 0)
		}
	}
	server.Write(raw)
	read(10) // the next request

	screens, version := session.Screens()
	if version != 1 || len(screens) != 2 || screens[0] != (desktop.Screen{ID: 10, Rect: desktop.Rect{Width: 2, Height: 2}}) ||
		screens[1] != (desktop.Screen{ID: 20, Rect: desktop.Rect{X: 2, Width: 2, Height: 2}}) {
		t.Fatalf("screens = %v, version %d", screens, version)
	}
	var shown mirrorPresenter
	if !session.Present(&shown) || shown.width != 4 || shown.height != 2 || shown.pix[0] != 1 || shown.pix[2*4] != 2 {
		t.Fatalf("picture = %dx%d %v", shown.width, shown.height, shown.pix[:12])
	}
	// Showing the second screen: the picture is that screen, the server is asked
	// for that screen alone, and the pointer lands on it. The request goes out
	// once the server has answered the one already outstanding.
	if err := session.SetViewRegion(screens[1].Rect); err != nil {
		t.Fatal(err)
	}
	if got := session.ViewRegion(); got != screens[1].Rect {
		t.Fatalf("view = %v", got)
	}
	if shown := session.ShownScreen(); shown != 20 {
		t.Fatalf("shown screen = %d, want 20", shown)
	}
	if !session.Present(&shown) || shown.width != 2 || shown.height != 2 {
		t.Fatalf("picture = %dx%d, want the screen's 2x2", shown.width, shown.height)
	}
	if shown.pix[0] != 2 || shown.pix[1*4] != 2 || shown.pix[3*4] != 2 {
		t.Fatalf("the screen's pixels = %v", shown.pix)
	}
	server.Write([]byte{0, 0, 0, 0}) // an update with nothing in it
	request = read(10)
	if request[1] != 0 || binary.BigEndian.Uint16(request[2:]) != 2 || binary.BigEndian.Uint16(request[4:]) != 0 ||
		binary.BigEndian.Uint16(request[6:]) != 2 || binary.BigEndian.Uint16(request[8:]) != 2 {
		t.Fatalf("request = %v, want a full one for the second screen", request)
	}
	go session.SendPointer(1, 1, desktop.ButtonLeft)
	pointer := read(6)
	if pointer[0] != 5 || binary.BigEndian.Uint16(pointer[2:]) != 3 || binary.BigEndian.Uint16(pointer[4:]) != 1 {
		t.Fatalf("pointer = %v, want it at 3,1 of the desktop", pointer)
	}
	go session.SendWheel(0, 0, desktop.Wheel{Y: -1}, 0)
	wheel := read(12)
	if binary.BigEndian.Uint16(wheel[2:]) != 2 || binary.BigEndian.Uint16(wheel[4:]) != 0 {
		t.Fatalf("wheel = %v, want it at 2,0 of the desktop", wheel)
	}
	// A region outside the desktop is refused and the view stays.
	if err := session.SetViewRegion(desktop.Rect{X: 3, Width: 2, Height: 2}); err == nil || session.ViewRegion() != screens[1].Rect {
		t.Fatalf("outside region: err %v, view %v", err, session.ViewRegion())
	}
	// All of it again: the whole desktop and a request for all of it.
	if err := session.SetViewRegion(desktop.Rect{}); err != nil {
		t.Fatal(err)
	}
	if session.ViewRegion() != (desktop.Rect{}) {
		t.Fatalf("view = %v, want all of the desktop", session.ViewRegion())
	}
	if shown := session.ShownScreen(); shown != 0 {
		t.Fatalf("shown screen = %d, want all of the desktop", shown)
	}
	if !session.Present(&shown) || shown.width != 4 || shown.height != 2 || shown.pix[0] != 1 || shown.pix[2*4] != 2 {
		t.Fatalf("picture = %dx%d %v", shown.width, shown.height, shown.pix[:12])
	}
	server.Write([]byte{0, 0, 0, 0})
	request = read(10)
	if request[1] != 0 || binary.BigEndian.Uint16(request[6:]) != 4 || binary.BigEndian.Uint16(request[8:]) != 2 {
		t.Fatalf("request = %v, want a full one for the whole desktop", request)
	}
}

// appleDisplay is one display of a DisplayInfo2 sent to a Session.
type appleDisplay struct {
	id         uint32
	x, y, w, h int
	main       bool
}

// appleDisplayInfoUpdate is a FramebufferUpdate carrying only a macOS Screen
// Sharing DisplayInfo2 rectangle.
func appleDisplayInfoUpdate(width, height int, shown uint32, displays ...appleDisplay) []byte {
	body := make([]byte, 20, 20+56*len(displays))
	binary.BigEndian.PutUint16(body[0:], 1)
	binary.BigEndian.PutUint16(body[6:], uint16(width))
	binary.BigEndian.PutUint16(body[8:], uint16(height))
	binary.BigEndian.PutUint32(body[10:], shown)
	binary.BigEndian.PutUint16(body[18:], uint16(len(displays)))
	for _, display := range displays {
		var entry [56]byte
		binary.BigEndian.PutUint32(entry[16:], display.id)
		binary.BigEndian.PutUint16(entry[20:], uint16(display.h))
		binary.BigEndian.PutUint16(entry[22:], uint16(display.w))
		binary.BigEndian.PutUint16(entry[28:], uint16(display.y))
		binary.BigEndian.PutUint16(entry[30:], uint16(display.x))
		binary.BigEndian.PutUint16(entry[32:], uint16(display.y+display.h))
		binary.BigEndian.PutUint16(entry[34:], uint16(display.x+display.w))
		if display.main {
			binary.BigEndian.PutUint32(entry[36:], 1)
		}
		body = append(body, entry[:]...)
	}
	update := []byte{0, 0, 0, 1, 0, 0, 0, 0, byte(width >> 8), byte(width), byte(height >> 8), byte(height), 0, 0, 0x04, 0x51}
	update = binary.BigEndian.AppendUint16(update, uint16(len(body)))
	return append(update, body...)
}

// A Mac that names its displays in DisplayInfo2 lets the session list them and
// switch between them on the server: SetDisplay is sent, the picture becomes
// the chosen display's, and the view is all of it.
func TestAppleDisplaySelection(t *testing.T) {
	session, server := open(t, desktop.Options{})
	defer session.Close()
	if session.CommandPastes() {
		t.Fatal("a server that has not identified itself as a Mac pastes with Command+V")
	}
	if step := session.WheelPixelsPerNotch(); step != 0 {
		t.Fatalf("WheelPixelsPerNotch = %v before DisplayInfo2, want the default", step)
	}
	read := func(n int) []byte {
		buffer := make([]byte, n)
		server.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(server, buffer); err != nil {
			t.Fatal(err)
		}
		return buffer
	}
	read(10) // the first request, for the whole 4x2 desktop
	// Two 2x2 displays side by side, drawn together.
	displays := []appleDisplay{{id: 10, w: 2, h: 2, main: true}, {id: 20, x: 2, w: 2, h: 2}}
	server.Write(appleDisplayInfoUpdate(4, 2, rfb.AllDisplays, displays...))
	request := read(10)
	if request[1] != 0 || binary.BigEndian.Uint16(request[6:]) != 4 || binary.BigEndian.Uint16(request[8:]) != 2 {
		t.Fatalf("request after DisplayInfo2 = %v, want a full 4x2 request", request)
	}
	screens, version := session.Screens()
	if version != 1 || len(screens) != 2 || screens[0] != (desktop.Screen{ID: 10, Rect: desktop.Rect{Width: 2, Height: 2}}) ||
		screens[1] != (desktop.Screen{ID: 20, Rect: desktop.Rect{X: 2, Width: 2, Height: 2}}) {
		t.Fatalf("screens = %v, version %d", screens, version)
	}
	if session.ShownScreen() != 0 || !session.ViewRegion().Empty() {
		t.Fatalf("shown = %d, view = %v, want all displays together", session.ShownScreen(), session.ViewRegion())
	}
	if !session.CommandPastes() {
		t.Fatal("macOS Screen Sharing's displays were not recognized for Command+V")
	}
	if step := session.WheelPixelsPerNotch(); step != 1 {
		t.Fatalf("WheelPixelsPerNotch = %v for macOS Screen Sharing, want 1", step)
	}
	// Choosing the second display asks the Mac for it alone.
	if err := session.SelectScreen(20); err != nil {
		t.Fatal(err)
	}
	if got := read(8); got[0] != 0x0d || got[1] != 0 || binary.BigEndian.Uint32(got[4:]) != 20 {
		t.Fatalf("SetDisplay = %v, want display 20", got)
	}
	// The Mac answers with the display's own 2x2 picture.
	server.Write(appleDisplayInfoUpdate(2, 2, 20, displays...))
	request = read(10)
	if request[1] != 0 || binary.BigEndian.Uint16(request[6:]) != 2 || binary.BigEndian.Uint16(request[8:]) != 2 {
		t.Fatalf("request after switching display = %v, want a full 2x2 request", request)
	}
	if width, height := session.Size(); width != 2 || height != 2 {
		t.Fatalf("size = %dx%d", width, height)
	}
	if session.ShownScreen() != 20 || !session.ViewRegion().Empty() {
		t.Fatalf("shown = %d, view = %v, want display 20 alone", session.ShownScreen(), session.ViewRegion())
	}
	// A second choice of the same display sends nothing.
	if err := session.SelectScreen(20); err != nil {
		t.Fatal(err)
	}
	// Choosing all of them asks the Mac for the combined picture again.
	if err := session.SelectScreen(0); err != nil {
		t.Fatal(err)
	}
	if got := read(8); got[0] != 0x0d || got[1] != 1 || binary.BigEndian.Uint32(got[4:]) != 0 {
		t.Fatalf("SetDisplay all = %v, want every display together", got)
	}
	server.Write(appleDisplayInfoUpdate(4, 2, rfb.AllDisplays, displays...))
	request = read(10)
	if request[1] != 0 || binary.BigEndian.Uint16(request[6:]) != 4 || binary.BigEndian.Uint16(request[8:]) != 2 {
		t.Fatalf("request after showing all = %v, want a full 4x2 request", request)
	}
	if session.ShownScreen() != 0 || !session.ViewRegion().Empty() {
		t.Fatalf("shown = %d, view = %v, want all displays together", session.ShownScreen(), session.ViewRegion())
	}
	if err := session.SelectScreen(99); err == nil {
		t.Fatal("selecting a display the Mac did not name succeeded")
	}
}

// A region chosen before the server's first update has sized the picture is
// kept: the session holds the choice, not the picture.
func TestViewChosenBeforeTheFirstUpdateHolds(t *testing.T) {
	session, server := open(t, desktop.Options{})
	defer session.Close()
	region := desktop.Rect{X: 2, Width: 2, Height: 2}
	if err := session.SetViewRegion(region); err != nil {
		t.Fatal(err)
	}
	if got := session.ViewRegion(); got != region {
		t.Fatalf("view = %v", got)
	}
	server.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(server, make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if width, height := session.Size(); width == region.Width && height == region.Height {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the picture never became the chosen region")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSendTextSendsShiftTabAndLineBreaks(t *testing.T) {
	session, server := open(t, desktop.Options{})
	defer session.Close()
	if err := session.SendText("_$A+\t-\r\n中\rX"); err != nil {
		t.Fatal(err)
	}
	want := []struct {
		down bool
		sym  uint32
	}{
		{true, 0xffe1}, {true, 0x5f}, {false, 0x5f}, {false, 0xffe1},
		{true, 0xffe1}, {true, 0x24}, {false, 0x24}, {false, 0xffe1},
		{true, 0xffe1}, {true, 0x41}, {false, 0x41}, {false, 0xffe1},
		{true, 0xffe1}, {true, 0x2b}, {false, 0x2b}, {false, 0xffe1},
		{true, 0xff09}, {false, 0xff09},
		{true, 0x2d}, {false, 0x2d},
		{true, 0xff0d}, {false, 0xff0d},
		{true, 0x01004e2d}, {false, 0x01004e2d},
		{true, 0xff0d}, {false, 0xff0d},
		{true, 0xffe1}, {true, 0x58}, {false, 0x58}, {false, 0xffe1},
	}
	server.SetReadDeadline(time.Now().Add(5 * time.Second))
	next := func() (down bool, sym uint32) {
		t.Helper()
		for {
			var kind [1]byte
			if _, err := io.ReadFull(server, kind[:]); err != nil {
				t.Fatal(err)
			}
			if kind[0] == 3 { // a FramebufferUpdateRequest the session sent on its own
				if _, err := io.ReadFull(server, make([]byte, 9)); err != nil {
					t.Fatal(err)
				}
				continue
			}
			var rest [7]byte
			if _, err := io.ReadFull(server, rest[:]); err != nil {
				t.Fatal(err)
			}
			if kind[0] != 4 {
				t.Fatalf("client message type %d, want a KeyEvent", kind[0])
			}
			return rest[0] == 1, binary.BigEndian.Uint32(rest[3:])
		}
	}
	for index, want := range want {
		down, sym := next()
		if down != want.down || sym != want.sym {
			t.Fatalf("key event %d = down %v sym %#x, want down %v sym %#x", index, down, sym, want.down, want.sym)
		}
	}
}

// A server that announces Apple's vendor version is macOS Screen Sharing, and
// its wheel moves a point per notch, so the workbench sends it a notch per
// pixel.
func TestAppleBannerUsesPerPixelWheel(t *testing.T) {
	session, _ := openWithBanner(t, desktop.Options{}, "RFB 003.889\n")
	defer session.Close()
	if step := session.WheelPixelsPerNotch(); step != 1 {
		t.Fatalf("WheelPixelsPerNotch = %v for RFB 003.889, want 1", step)
	}
}

// Wheel clicks to macOS Screen Sharing are sent in one write, and paced so a
// gesture cannot hand the server more than it keeps up with.
func TestAppleScreenSharingWheelIsBatchedAndPaced(t *testing.T) {
	session, server := openWithBanner(t, desktop.Options{}, "RFB 003.889\n")
	defer session.Close()
	read := func(n int) []byte {
		t.Helper()
		server.SetReadDeadline(time.Now().Add(5 * time.Second))
		buffer := make([]byte, n)
		if _, err := io.ReadFull(server, buffer); err != nil {
			t.Fatal(err)
		}
		return buffer
	}
	read(10) // the first update request
	clock := time.Unix(1000, 0)
	session.wheelClock = func() time.Time { return clock }
	if err := session.SendWheel(3, 4, desktop.Wheel{Y: 300}, desktop.ButtonLeft); err != nil {
		t.Fatal(err)
	}
	// The burst is 200 notches; the remaining 100 are held back.
	burst := read(appleWheelBurst * 12)
	for index := 0; index < appleWheelBurst; index++ {
		press := burst[index*12 : index*12+6]
		release := burst[index*12+6 : index*12+12]
		if press[0] != 5 || press[1] != 1|rfbWheelDown || press[2] != 0 || press[3] != 3 || press[4] != 0 || press[5] != 4 {
			t.Fatalf("press %d = %v, want wheel down at 3,4 with left held", index, press)
		}
		if release[0] != 5 || release[1] != 1 || release[2] != 0 || release[3] != 3 || release[4] != 0 || release[5] != 4 {
			t.Fatalf("release %d = %v, want left held at 3,4", index, release)
		}
	}
	// With the burst spent, a notch now waits for the clock.
	if err := session.SendWheel(3, 4, desktop.Wheel{Y: -1}, 0); err != nil {
		t.Fatal(err)
	}
	server.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := server.Read(make([]byte, 12)); err == nil {
		t.Fatalf("a notch past the burst sent %d bytes, want none", n)
	}
	// Half a second refills the budget, capped at the burst, so a wheel up goes.
	clock = clock.Add(500 * time.Millisecond)
	if err := session.SendWheel(3, 4, desktop.Wheel{Y: -1}, 0); err != nil {
		t.Fatal(err)
	}
	if got := read(12); !bytes.Equal(got, []byte{5, rfbWheelUp, 0, 3, 0, 4, 5, 0, 0, 3, 0, 4}) {
		t.Fatalf("wheel up after refill = %v", got)
	}
}

// Servers that scroll lines keep one wheel message sequence per notch, bounded
// to what one gesture sends.
func TestStandardWheelIsBatchedAndBounded(t *testing.T) {
	session, server := open(t, desktop.Options{})
	defer session.Close()
	server.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(server, make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	if err := session.SendWheel(3, 4, desktop.Wheel{Y: 30}, 0); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, maxNotches*12)
	if _, err := io.ReadFull(server, got); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < maxNotches; index++ {
		if press := got[index*12 : index*12+6]; !bytes.Equal(press, []byte{5, rfbWheelDown, 0, 3, 0, 4}) {
			t.Fatalf("press %d = %v", index, press)
		}
		if release := got[index*12+6 : index*12+12]; !bytes.Equal(release, []byte{5, 0, 0, 3, 0, 4}) {
			t.Fatalf("release %d = %v", index, release)
		}
	}
}
