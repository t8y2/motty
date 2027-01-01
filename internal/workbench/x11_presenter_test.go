package workbench

import (
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

type x11TestClient struct {
	t      *testing.T
	conn   net.Conn
	base   uint32
	mask   uint32
	nextID uint32
}

func startX11PresenterClient(t *testing.T, display *x11Windows) *x11TestClient {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	setup := []byte{'l', 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	go display.Serve(setup, serverSide)
	c := &x11TestClient{t: t, conn: clientSide}
	prefix := make([]byte, 8)
	if _, err := io.ReadFull(clientSide, prefix); err != nil {
		t.Fatal(err)
	}
	if prefix[0] != 1 {
		t.Fatalf("setup status = %d", prefix[0])
	}
	length := int(binary.LittleEndian.Uint16(prefix[6:])) * 4
	body := make([]byte, length)
	if _, err := io.ReadFull(clientSide, body); err != nil {
		t.Fatal(err)
	}
	c.base = binary.LittleEndian.Uint32(body[4:])
	c.mask = binary.LittleEndian.Uint32(body[8:])
	t.Cleanup(func() { clientSide.Close() })
	return c
}

func (c *x11TestClient) alloc() uint32 {
	c.nextID++
	return c.base | c.nextID
}

func (c *x11TestClient) send(opcode, data byte, payload []byte) {
	c.t.Helper()
	buf := make([]byte, (4+len(payload)+3)&^3)
	buf[0] = opcode
	buf[1] = data
	binary.LittleEndian.PutUint16(buf[2:], uint16(len(buf)/4))
	copy(buf[4:], payload)
	if _, err := c.conn.Write(buf); err != nil {
		c.t.Fatal(err)
	}
}

func x11u16(b *[]byte, v uint16) { *b = binary.LittleEndian.AppendUint16(*b, v) }
func x11u32(b *[]byte, v uint32) { *b = binary.LittleEndian.AppendUint32(*b, v) }

func (c *x11TestClient) createWindow(id uint32, wrapper uint32, x, y, w, h int, mask uint32) {
	var p []byte
	x11u32(&p, id)
	x11u32(&p, wrapper)
	x11u16(&p, uint16(x))
	x11u16(&p, uint16(y))
	x11u16(&p, uint16(w))
	x11u16(&p, uint16(h))
	x11u16(&p, 0)
	x11u16(&p, 1)
	x11u32(&p, 0)
	if mask != 0 {
		x11u32(&p, cwEventMaskTest)
		x11u32(&p, mask)
	} else {
		x11u32(&p, 0)
	}
	c.send(1, 0, p)
}

const (
	cwEventMaskTest    = 1 << 11
	opMapWindowTest    = 8
	opPolyFillRectTest = 70
	opCreateGCTest     = 55
	opChangeGCTest     = 56
	opConfigureTest    = 12
	opInternAtomTest   = 16
	opChangePropTest   = 18
)

func (c *x11TestClient) mapWindow(id uint32) {
	var p []byte
	x11u32(&p, id)
	c.send(opMapWindowTest, 0, p)
}

func (c *x11TestClient) fill(id, gc uint32, r gfx.Rect) {
	var p []byte
	x11u32(&p, id)
	x11u32(&p, gc)
	x11u16(&p, uint16(int16(r.X)))
	x11u16(&p, uint16(int16(r.Y)))
	x11u16(&p, uint16(r.Width))
	x11u16(&p, uint16(r.Height))
	c.send(opPolyFillRectTest, 0, p)
}

func (c *x11TestClient) configureSize(id uint32, w, h int) {
	var p []byte
	x11u32(&p, id)
	x11u16(&p, 4|8) // width | height
	x11u16(&p, 0)
	x11u32(&p, uint32(w))
	x11u32(&p, uint32(h))
	c.send(opConfigureTest, 0, p)
}

func x11SetupTestState(t *testing.T, application *app.Application) (*State, *remoteWindowHost) {
	t.Helper()
	dir := testProfileDir(t)
	state := newTestState(t, Options{
		StatePath:         filepath.Join(dir, "state.json"),
		KnownHostsPath:    filepath.Join(dir, "known_hosts"),
		OpenContentWindow: application.OpenContentWindow,
		Post:              func(fn func()) { application.Delivery().Post(fn) },
	})
	state.viewport = gfx.Size{Width: 1400, Height: 900}
	state.SetWindow(
		func() (gfx.Rect, bool) { return gfx.Rect{X: 100, Y: 100, Width: 1400, Height: 900}, true },
		func() bool { return true },
	)
	t.Cleanup(func() { state.Close() })
	return state, nil
}

func TestX11PresenterShowsRoutesInputAndCloses(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _ := x11SetupTestState(t, application)
		builtin := state.x11Builtin()
		display := builtin.(*x11Windows)
		c := startX11PresenterClient(t, display)

		root := uint32(0x100)
		win := c.alloc()
		const inputMask = 1<<0 | 1<<1 | 1<<2 | 1<<3 | 1<<6 // Key/Button press+release, PointerMotion
		c.createWindow(win, root, 0, 0, 120, 80, inputMask)
		c.mapWindow(win)
		gc := c.alloc()
		var p []byte
		x11u32(&p, gc)
		x11u32(&p, win)
		x11u32(&p, 0)
		c.send(opCreateGCTest, 0, p)
		p = nil
		x11u32(&p, gc)
		x11u32(&p, 1<<2) // gcForeground
		x11u32(&p, 0x00ff00)
		c.send(opChangeGCTest, 0, p)
		c.fill(win, gc, gfx.Rect{X: 4, Y: 6, Width: 20, Height: 10})

		host.until(t, func() bool { return len(host.windows) == 1 })
		w := host.windows[0]
		if w.config.Title != "X11" {
			t.Fatalf("title = %q", w.config.Title)
		}
		if w.config.WindowMode != app.WindowTitled {
			t.Fatalf("decorated X window opened in mode %d", w.config.WindowMode)
		}
		var canvas gfx.Canvas
		size := gfx.Size{Width: float32(w.config.Width), Height: float32(w.config.Height)}
		w.config.Paint(&canvas, size)
		hits := canvas.Hits()
		found := false
		for _, hit := range hits {
			if hit.Role == gfx.RoleTerminal && hit.Label == "X11" {
				found = true
			}
		}
		if !found {
			t.Fatalf("canvas has no X11 window hit: %+v", hits)
		}
		pix, width, height, ok := display.server.Snapshot(win)
		if !ok || width != 120 || height != 80 {
			t.Fatalf("snapshot %dx%d ok=%v", width, height, ok)
		}
		off := (6*width + 4) * 4
		if pix[off+1] != 255 || pix[off] != 0 || pix[off+2] != 0 {
			t.Fatalf("filled pixel BGRA = %v", pix[off:off+4])
		}

		// Presenter input reaches the X client, in window coordinates.
		w.config.OnPointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: 30, Y: 40})
		ev := c.readEvent(t, 4) // ButtonPress
		if ev[1] != 1 || int16(binary.LittleEndian.Uint16(ev[24:])) != 30 || int16(binary.LittleEndian.Uint16(ev[26:])) != 40 {
			t.Fatalf("button event detail=%d coords=%d,%d", ev[1], int16(binary.LittleEndian.Uint16(ev[24:])), int16(binary.LittleEndian.Uint16(ev[26:])))
		}
		w.config.OnPointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: 30, Y: 40})
		c.readEvent(t, 5)

		w.config.OnKey(gfx.KeyEvent{Key: gfx.KeyUnknown, Text: "a"})
		ev = c.readEvent(t, 2) // KeyPress
		if ev[1] != 38 {
			t.Fatalf("keycode = %d", ev[1])
		}
		w.config.OnKey(gfx.KeyEvent{Key: gfx.KeyUnknown, Text: "a", Release: true})
		c.readEvent(t, 3)

		// Renaming the X window updates the presenter metadata; resizing too.
		titleAtom := c.internAtom("WM_NAME")
		stringAtom := c.internAtom("STRING")
		p = nil
		x11u32(&p, win)
		x11u32(&p, titleAtom)
		x11u32(&p, stringAtom)
		p = append(p, 8, 0, 0, 0)
		x11u32(&p, 5)
		p = append(p, "Hello"...)
		c.send(opChangePropTest, 0, p)
		c.configureSize(win, 160, 100)
		host.until(t, func() bool {
			info, ok := display.server.WindowInfo(win)
			return ok && info.Title == "Hello" && info.Width == 160 && info.Height == 100
		})
		// Resizing the Motty content window resizes the X window as a window
		// manager does.
		w.config.OnResize(gfx.Size{Width: 200, Height: 150})
		host.until(t, func() bool {
			info, ok := display.server.WindowInfo(win)
			return ok && info.Width == 200 && info.Height == 150
		})

		// Closing from the presenter destroys a window without delete protocol.
		w.config.OnCloseRequest(func() {})
		host.until(t, func() bool {
			_, ok := display.server.WindowInfo(win)
			return !ok
		})
	})
}

func (c *x11TestClient) internAtom(name string) uint32 {
	var p []byte
	x11u16(&p, uint16(len(name)))
	x11u16(&p, 0)
	p = append(p, name...)
	c.send(opInternAtomTest, 0, p)
	head := c.readEventRaw(c.t)
	if head[0] != 1 {
		c.t.Fatalf("intern atom reply type=%d", head[0])
	}
	length := int(binary.LittleEndian.Uint32(head[4:])) * 4
	if length > 0 {
		io.ReadFull(c.conn, make([]byte, length))
	}
	return binary.LittleEndian.Uint32(head[8:])
}

func (c *x11TestClient) readEventRaw(t *testing.T) []byte {
	t.Helper()
	buf := make([]byte, 32)
	_ = c.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(c.conn, buf); err != nil {
		t.Fatal(err)
	}
	return buf
}

func (c *x11TestClient) readEvent(t *testing.T, want byte) []byte {
	t.Helper()
	for {
		ev := c.readEventRaw(t)
		if ev[0] == want {
			return ev
		}
	}
}

func TestX11PresenterOpensUndecoratedWindowFramelessAndForwardsDrags(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _ := x11SetupTestState(t, application)
		display := state.x11Builtin().(*x11Windows)
		c := startX11PresenterClient(t, display)
		win := c.alloc()
		c.createWindow(win, 0x100, 0, 0, 120, 80, 0)
		// The client asks for no window manager decorations, as a toolkit with
		// client-side decorations does.
		motif := c.internAtom("_MOTIF_WM_HINTS")
		var p []byte
		x11u32(&p, win)
		x11u32(&p, motif)
		x11u32(&p, motif)
		p = append(p, 32, 0, 0, 0)
		x11u32(&p, 5)
		x11u32(&p, 2) // MWM_HINTS_DECORATIONS
		x11u32(&p, 0)
		x11u32(&p, 0) // no decorations
		x11u32(&p, 0)
		x11u32(&p, 0)
		c.send(opChangePropTest, 0, p)
		c.mapWindow(win)
		host.until(t, func() bool { return len(host.windows) == 1 })
		w := host.windows[0]
		if w.config.WindowMode != app.WindowFrameless {
			t.Fatalf("undecorated X window opened in mode %d", w.config.WindowMode)
		}
		if w.config.WindowBorderColor != nil {
			if color := w.config.WindowBorderColor(); color.Alpha != 0 {
				t.Fatalf("frameless window border color = %+v, want transparent", color)
			}
		}

		moveResize := c.internAtom("_NET_WM_MOVERESIZE")
		sendMoveResize := func(direction uint32) {
			var p []byte
			x11u32(&p, 0x100) // root
			x11u32(&p, 0)
			ev := make([]byte, 32)
			ev[0] = 33 // ClientMessage
			ev[1] = 32
			binary.LittleEndian.PutUint32(ev[4:], win)
			binary.LittleEndian.PutUint32(ev[8:], moveResize)
			binary.LittleEndian.PutUint32(ev[12:], 100)
			binary.LittleEndian.PutUint32(ev[16:], 200)
			binary.LittleEndian.PutUint32(ev[20:], direction)
			binary.LittleEndian.PutUint32(ev[24:], 1)
			binary.LittleEndian.PutUint32(ev[28:], 1)
			p = append(p, ev...)
			c.send(25, 0, p) // SendEvent
		}
		sendMoveResize(8)
		host.until(t, func() bool { return w.moves == 1 })
		sendMoveResize(0)
		host.until(t, func() bool { return len(w.edges) == 1 })
		if w.edges[0] != app.EdgeTopLeft {
			t.Fatalf("resize edge = %d, want %d", w.edges[0], app.EdgeTopLeft)
		}
	})
}

func TestX11PresenterOpensInitialMaximizedWindow(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _ := x11SetupTestState(t, application)
		display := state.x11Builtin().(*x11Windows)
		c := startX11PresenterClient(t, display)
		win := c.alloc()
		c.createWindow(win, 0x100, 0, 0, 120, 80, 0)
		stateAtom := c.internAtom("_NET_WM_STATE")
		horzAtom := c.internAtom("_NET_WM_STATE_MAXIMIZED_HORZ")
		vertAtom := c.internAtom("_NET_WM_STATE_MAXIMIZED_VERT")
		var p []byte
		x11u32(&p, win)
		x11u32(&p, stateAtom)
		x11u32(&p, 4) // XA_ATOM
		p = append(p, 32, 0, 0, 0)
		x11u32(&p, 2)
		x11u32(&p, horzAtom)
		x11u32(&p, vertAtom)
		c.send(opChangePropTest, 0, p)
		c.mapWindow(win)
		host.until(t, func() bool { return len(host.windows) == 1 })
		w := host.windows[0]
		info, ok := display.server.WindowInfo(win)
		if !ok || !info.Maximized || info.Width <= 120 || info.Height <= 80 {
			t.Fatalf("window info = %+v ok=%v", info, ok)
		}
		if !w.config.Maximized {
			t.Fatal("presenter did not open the maximized X window maximized")
		}
		if w.config.Width != info.Width || w.config.Height != info.Height {
			t.Fatalf("presenter size = %dx%d, X window = %dx%d", w.config.Width, w.config.Height, info.Width, info.Height)
		}
	})
}

func TestX11PresenterSendsPointerLeaveWhenCursorExits(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _ := x11SetupTestState(t, application)
		display := state.x11Builtin().(*x11Windows)
		c := startX11PresenterClient(t, display)
		win := c.alloc()
		const mask = 1<<4 | 1<<5 | 1<<6 // EnterWindow, LeaveWindow, PointerMotion
		c.createWindow(win, 0x100, 0, 0, 120, 80, mask)
		c.mapWindow(win)
		host.until(t, func() bool { return len(host.windows) == 1 })
		w := host.windows[0]
		var canvas gfx.Canvas
		w.config.Paint(&canvas, gfx.Size{Width: 120, Height: 80})

		w.config.OnPointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 30, Y: 40})
		enter := c.readEvent(t, 7) // EnterNotify
		if enter[1] != 0 || binary.LittleEndian.Uint32(enter[12:]) != win ||
			int16(binary.LittleEndian.Uint16(enter[24:])) != 30 || int16(binary.LittleEndian.Uint16(enter[26:])) != 40 {
			t.Fatalf("enter event detail=%d win=%#x coords=%d,%d", enter[1], binary.LittleEndian.Uint32(enter[12:]),
				int16(binary.LittleEndian.Uint16(enter[24:])), int16(binary.LittleEndian.Uint16(enter[26:])))
		}

		w.config.OnPointer(gfx.PointerEvent{Kind: gfx.PointerExit})
		leave := c.readEvent(t, 8) // LeaveNotify
		if leave[1] != 0 || binary.LittleEndian.Uint32(leave[12:]) != win ||
			int16(binary.LittleEndian.Uint16(leave[24:])) != 30 || int16(binary.LittleEndian.Uint16(leave[26:])) != 40 {
			t.Fatalf("leave event detail=%d win=%#x coords=%d,%d", leave[1], binary.LittleEndian.Uint32(leave[12:]),
				int16(binary.LittleEndian.Uint16(leave[24:])), int16(binary.LittleEndian.Uint16(leave[26:])))
		}
	})
}

func (c *x11TestClient) advertiseDeleteProtocol(win uint32) (uint32, uint32) {
	protocols := c.internAtom("WM_PROTOCOLS")
	deleteAtom := c.internAtom("WM_DELETE_WINDOW")
	var p []byte
	x11u32(&p, win)
	x11u32(&p, protocols)
	x11u32(&p, 4) // XA_ATOM
	p = append(p, 32, 0, 0, 0)
	x11u32(&p, 1)
	x11u32(&p, deleteAtom)
	c.send(opChangePropTest, 0, p)
	return protocols, deleteAtom
}

func TestX11PresenterWaitsForDeleteProtocolBeforeClosing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		opcode byte
	}{
		{name: "destroy", opcode: 4},
		{name: "unmap", opcode: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
				state, _ := x11SetupTestState(t, application)
				display := state.x11Builtin().(*x11Windows)
				c := startX11PresenterClient(t, display)
				win := c.alloc()
				c.createWindow(win, 0x100, 0, 0, 120, 80, 0)
				protocols, deleteAtom := c.advertiseDeleteProtocol(win)
				c.mapWindow(win)
				host.until(t, func() bool {
					info, ok := display.server.WindowInfo(win)
					return ok && info.CanDelete && len(host.windows) == 1
				})
				w := host.windows[0]

				allowed := false
				w.config.OnCloseRequest(func() { allowed = true })
				if allowed {
					t.Fatal("OnCloseRequest allowed closing immediately despite WM_DELETE_WINDOW")
				}
				if w.done {
					t.Fatal("native window closed before the X client responded to WM_DELETE_WINDOW")
				}
				ev := c.readEvent(t, 33) // ClientMessage
				if binary.LittleEndian.Uint32(ev[8:]) != protocols || binary.LittleEndian.Uint32(ev[12:]) != deleteAtom {
					t.Fatalf("unexpected ClientMessage atoms %d/%d", binary.LittleEndian.Uint32(ev[8:]), binary.LittleEndian.Uint32(ev[12:]))
				}
				if binary.LittleEndian.Uint32(ev[16:]) == 0 {
					t.Fatal("WM_DELETE_WINDOW timestamp = 0, want non-zero server time")
				}

				// Once the client unmaps or destroys the window, the presenter closes.
				var p []byte
				x11u32(&p, win)
				c.send(tc.opcode, 0, p)
				host.until(t, func() bool { return w.done && display.open[win] == nil })
			})
		})
	}
}

func TestX11PresenterClosedByWindowNotifiesServer(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _ := x11SetupTestState(t, application)
		display := state.x11Builtin().(*x11Windows)
		c := startX11PresenterClient(t, display)

		// Window without WM_DELETE_WINDOW is destroyed when OnClosed fires directly.
		win1 := c.alloc()
		c.createWindow(win1, 0x100, 0, 0, 120, 80, 0)
		c.mapWindow(win1)
		host.until(t, func() bool { return len(host.windows) == 1 })
		host.windows[0].config.OnClosed()
		host.until(t, func() bool {
			_, ok := display.server.WindowInfo(win1)
			return !ok && display.open[win1] == nil
		})

		// Window with WM_DELETE_WINDOW receives WM_DELETE_WINDOW when OnClosed fires directly.
		win2 := c.alloc()
		c.createWindow(win2, 0x100, 0, 0, 120, 80, 0)
		protocols, deleteAtom := c.advertiseDeleteProtocol(win2)
		c.mapWindow(win2)
		host.until(t, func() bool {
			info, ok := display.server.WindowInfo(win2)
			return ok && info.CanDelete && len(host.windows) == 2
		})
		host.windows[1].config.OnClosed()
		ev := c.readEvent(t, 33)
		if binary.LittleEndian.Uint32(ev[4:]) != win2 || binary.LittleEndian.Uint32(ev[8:]) != protocols || binary.LittleEndian.Uint32(ev[12:]) != deleteAtom {
			t.Fatalf("unexpected ClientMessage for win2: win=%#x atoms=%d/%d", binary.LittleEndian.Uint32(ev[4:]), binary.LittleEndian.Uint32(ev[8:]), binary.LittleEndian.Uint32(ev[12:]))
		}
		if display.open[win2] != nil {
			t.Fatal("closed window remained in display.open")
		}
	})
}

func TestX11PresenterForceClosesUnresponsiveDeleteWindow(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _ := x11SetupTestState(t, application)
		display := state.x11Builtin().(*x11Windows)
		c := startX11PresenterClient(t, display)
		win := c.alloc()
		c.createWindow(win, 0x100, 0, 0, 120, 80, 0)
		protocols, deleteAtom := c.advertiseDeleteProtocol(win)
		c.mapWindow(win)
		host.until(t, func() bool {
			info, ok := display.server.WindowInfo(win)
			return ok && info.CanDelete && len(host.windows) == 1
		})
		w := host.windows[0]
		m := state.messages

		// First close sends WM_DELETE_WINDOW and keeps the window open without a dialog.
		allowed := false
		w.config.OnCloseRequest(func() { allowed = true })
		if allowed || w.done || len(host.windows) != 1 {
			t.Fatalf("first close: allowed=%v done=%v windows=%d; want wait with no dialog", allowed, w.done, len(host.windows))
		}
		ev := c.readEvent(t, 33)
		if binary.LittleEndian.Uint32(ev[8:]) != protocols || binary.LittleEndian.Uint32(ev[12:]) != deleteAtom {
			t.Fatalf("unexpected ClientMessage atoms %d/%d", binary.LittleEndian.Uint32(ev[8:]), binary.LittleEndian.Uint32(ev[12:]))
		}

		// Second close re-sends WM_DELETE_WINDOW (per ICCCM) and opens a Viva
		// confirmation window with non-overlapping buttons even though the X
		// window itself is only 120x80.
		w.config.OnCloseRequest(func() { allowed = true })
		ev = c.readEvent(t, 33)
		if binary.LittleEndian.Uint32(ev[8:]) != protocols || binary.LittleEndian.Uint32(ev[12:]) != deleteAtom {
			t.Fatalf("second close did not re-send WM_DELETE_WINDOW: atoms %d/%d", binary.LittleEndian.Uint32(ev[8:]), binary.LittleEndian.Uint32(ev[12:]))
		}
		host.until(t, func() bool { return len(host.windows) == 2 })
		confirm := host.windows[1]
		if confirm.config.Width < 320 || confirm.config.Height < 128 {
			t.Fatalf("confirmation window too small: %dx%d", confirm.config.Width, confirm.config.Height)
		}

		var canvas gfx.Canvas
		size := gfx.Size{Width: float32(confirm.config.Width), Height: float32(confirm.config.Height)}
		confirm.config.Paint(&canvas, size)
		var waitHit, forceHit gfx.Hit
		var sawWait, sawForce bool
		for _, hit := range canvas.Hits() {
			if hit.Role == gfx.RoleButton && hit.Label == m.X11ForceCloseWait {
				waitHit, sawWait = hit, true
			}
			if hit.Role == gfx.RoleButton && hit.Label == m.X11ForceCloseAction {
				forceHit, sawForce = hit, true
			}
		}
		if !sawWait || !sawForce {
			t.Fatalf("confirmation window missing buttons: wait=%v force=%v hits=%+v", sawWait, sawForce, canvas.Hits())
		}
		if waitHit.Bounds.X+waitHit.Bounds.Width > forceHit.Bounds.X {
			t.Fatalf("confirmation buttons overlap: wait=%+v force=%+v", waitHit.Bounds, forceHit.Bounds)
		}

		// Clicking Keep waiting closes only the confirmation window.
		clickButton := func(hit gfx.Hit) {
			canvas.Reset()
			canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
			confirm.config.Paint(&canvas, size)
			canvas.EndEventPass()
			canvas.RunAfterPaint()
		}
		clickButton(waitHit)
		host.until(t, func() bool { return confirm.done })
		if allowed || w.done {
			t.Fatalf("clicking Keep waiting closed X window: allowed=%v done=%v", allowed, w.done)
		}

		// Closing again re-sends WM_DELETE_WINDOW and re-opens the dialog;
		// clicking Force close destroys the X window and allows closing.
		w.config.OnCloseRequest(func() { allowed = true })
		c.readEvent(t, 33)
		host.until(t, func() bool { return len(host.windows) == 3 })
		confirm = host.windows[2]
		canvas = gfx.Canvas{}
		confirm.config.Paint(&canvas, size)
		sawForce = false
		for _, hit := range canvas.Hits() {
			if hit.Role == gfx.RoleButton && hit.Label == m.X11ForceCloseAction {
				forceHit, sawForce = hit, true
			}
		}
		if !sawForce {
			t.Fatal("re-opened confirmation window missing Force close button")
		}
		clickButton(forceHit)
		host.until(t, func() bool {
			_, ok := display.server.WindowInfo(win)
			return allowed && confirm.done && !ok && display.open[win] == nil
		})
	})
}
