package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"motty/internal/desktop"
	"motty/internal/desktopremote"
	"motty/internal/spice/spicetest"
)

// realDesktopConn opens a /desktop WebSocket served by the relay's real
// protocol backends (service.Open is nil).
func realDesktopConn(t *testing.T, service *desktopService) (*websocket.Conn, func()) {
	t.Helper()
	server := httptest.NewServer(service)
	address := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(address, nil)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	return conn, func() {
		_ = conn.Close()
		server.Close()
	}
}

func sendDesktop(t *testing.T, conn *websocket.Conn, message desktopremote.Message) {
	t.Helper()
	data, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		t.Fatal(err)
	}
}

// waitDesktopReady reads until the relay reports ready and the first picture
// update arrives. Returns the update pixels.
func waitDesktopReady(t *testing.T, conn *websocket.Conn, protocol string, width, height int, wantPixels []byte) []byte {
	t.Helper()
	var ready, resized bool
	var pix []byte
	var fail string
	for !(ready && resized && pix != nil) && fail == "" {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read desktop websocket: %v", err)
		}
		if kind == websocket.BinaryMessage {
			header, ok := desktopremote.DecodeFrameHeader(data)
			if !ok {
				t.Fatal("bad binary frame")
			}
			if header.Kind == desktopremote.FrameResize {
				if header.Width != width || header.Height != height {
					t.Fatalf("resize = %dx%d, want %dx%d", header.Width, header.Height, width, height)
				}
				resized = true
			}
			if header.Kind == desktopremote.FrameUpdate && header.Width == width && header.Height == height {
				candidate := data[header.PixelsOffset:]
				if wantPixels == nil || bytes.Equal(candidate[:min(len(candidate), len(wantPixels))], wantPixels) {
					pix = append([]byte(nil), candidate...)
				}
			}
			continue
		}
		var message desktopremote.Message
		if err := json.Unmarshal(data, &message); err != nil {
			t.Fatal(err)
		}
		switch message.Op {
		case desktopremote.OpReady:
			if message.Info == nil || message.Info.Protocol != protocol {
				t.Fatalf("ready info = %+v, want protocol %s", message.Info, protocol)
			}
			ready = true
		case desktopremote.OpAsk:
			// VNC with no authentication and SPICE ticket empty ask nothing;
			// reject any unexpected question so a hang becomes a clear failure.
			sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpAnswer, ID: message.ID, Answer: &desktopremote.Answer{Error: "unexpected ask"}})
		case desktopremote.OpFailed:
			fail = message.Error
		case desktopremote.OpEnded:
			fail = "ended: " + message.Error
		}
	}
	if fail != "" {
		t.Fatalf("desktop failed: %s", fail)
	}
	if pix == nil {
		t.Fatal("no picture reached the page")
	}
	return pix
}

// rfbTestServer is a real RFB 3.8 server over TCP: no authentication, one raw
// framebuffer update, and it records the pointer and key events the relay's
// VNC client sends.
type rfbTestServer struct {
	listener net.Listener
	pointers chan [2]int
	keys     chan uint32
}

func startRFBServer(t *testing.T, width, height int, fill [4]byte) *rfbTestServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &rfbTestServer{listener: listener, pointers: make(chan [2]int, 8), keys: make(chan uint32, 16)}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go server.serve(conn, width, height, fill)
		}
	}()
	return server
}

func (s *rfbTestServer) serve(conn net.Conn, width, height int, fill [4]byte) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte("RFB 003.008\n")); err != nil {
		return
	}
	if _, err := io.ReadFull(conn, make([]byte, 12)); err != nil {
		return
	}
	// One security type: None (1).
	if _, err := conn.Write([]byte{1, 1}); err != nil {
		return
	}
	if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
		return
	}
	// SecurityResult OK.
	if _, err := conn.Write([]byte{0, 0, 0, 0}); err != nil {
		return
	}
	if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil { // ClientInit shared
		return
	}
	init := []byte{0, byte(width), 0, byte(height)}
	init = append(init, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 7)
	init = append(init, "realrfb"...)
	if _, err := conn.Write(init); err != nil { // ServerInit: 2 + 2 + 16 + 4 + name
		return
	}
	sentUpdate := false
	header := make([]byte, 1)
	for {
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		switch header[0] {
		case 0: // SetPixelFormat
			if _, err := io.ReadFull(conn, make([]byte, 19)); err != nil {
				return
			}
		case 2: // SetEncodings: pad(1), number-of-encodings(2), then int32 each
			length := make([]byte, 3)
			if _, err := io.ReadFull(conn, length); err != nil {
				return
			}
			count := int(binary.BigEndian.Uint16(length[1:3]))
			if count > 1024 {
				return
			}
			if _, err := io.ReadFull(conn, make([]byte, 4*count)); err != nil {
				return
			}
		case 3: // FramebufferUpdateRequest
			if _, err := io.ReadFull(conn, make([]byte, 9)); err != nil {
				return
			}
			if sentUpdate {
				continue
			}
			sentUpdate = true
			update := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, byte(width), 0, byte(height), 0, 0, 0, 0}
			for i := 0; i < width*height; i++ {
				update = append(update, fill[:]...)
			}
			if _, err := conn.Write(update); err != nil {
				return
			}
		case 4: // KeyEvent
			body := make([]byte, 7)
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
			keysym := binary.BigEndian.Uint32(body[3:7])
			select {
			case s.keys <- keysym:
			default:
			}
		case 5: // PointerEvent
			body := make([]byte, 5)
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
			x := int(binary.BigEndian.Uint16(body[1:3]))
			y := int(binary.BigEndian.Uint16(body[3:5]))
			select {
			case s.pointers <- [2]int{x, y}:
			default:
			}
		case 6: // ClientCutText
			length := make([]byte, 7)
			if _, err := io.ReadFull(conn, length); err != nil {
				return
			}
			n := binary.BigEndian.Uint32(length[3:7])
			if _, err := io.ReadFull(conn, make([]byte, n)); err != nil {
				return
			}
		default:
			return
		}
	}
}

func TestDesktopRunsRealVNCAndSPICEProtocols(t *testing.T) {
	t.Run("vnc", func(t *testing.T) {
		const width, height = 8, 4
		fill := [4]byte{10, 20, 30, 0}
		server := startRFBServer(t, width, height, fill)
		tcp := server.listener.Addr().(*net.TCPAddr)
		conn, cleanup := realDesktopConn(t, &desktopService{})
		defer cleanup()
		sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpOpen, Request: &desktopremote.Request{
			Protocol: "vnc", Address: "127.0.0.1", Port: tcp.Port, Width: width, Height: height,
		}})
		waitDesktopReady(t, conn, "VNC", width, height, bytes.Repeat(fill[:], width*height))

		sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpPointer, X: 3, Y: 2, Buttons: desktop.ButtonLeft})
		select {
		case pointer := <-server.pointers:
			if pointer != [2]int{3, 2} {
				t.Fatalf("pointer = %v, want [3 2]", pointer)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("pointer did not reach the real RFB server")
		}
		sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpKey, Key: &desktop.KeyEvent{Key: desktop.KeyEnter, Down: true}})
		select {
		case keysym := <-server.keys:
			if keysym != 0xff0d {
				t.Fatalf("keysym = %#x, want Enter", keysym)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("key did not reach the real RFB server")
		}
		sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpClose})
	})

	t.Run("spice", func(t *testing.T) {
		const width, height = 16, 8
		const fill = 0x00123456
		server, err := spicetest.Start(spicetest.Config{
			MiniHeader: false, AuthSelection: true, Agent: true, Cursor: true,
			DisplayWidth: width, DisplayHeight: height, Fill: fill,
		})
		if err != nil {
			t.Fatalf("start SPICE server: %v", err)
		}
		t.Cleanup(server.Close)
		host, portText, err := net.SplitHostPort(server.Addr())
		if err != nil {
			t.Fatal(err)
		}
		var port int
		for _, ch := range portText {
			port = port*10 + int(ch-'0')
		}
		conn, cleanup := realDesktopConn(t, &desktopService{})
		defer cleanup()
		sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpOpen, Request: &desktopremote.Request{
			Protocol: "spice", Address: host, Port: port,
		}})
		// SPICE needs the mini-header/agent/cursor channels established before
		// its display fills; waitDesktopReady verifies the ready info and pixels.
		waitDesktopReady(t, conn, "SPICE", width, height, nil)
		inputs, err := server.WaitChannel(3, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpPointer, X: 10, Y: 5, Buttons: desktop.ButtonLeft})
		select {
		case motion := <-inputs.Messages():
			if motion.Type != 111 || len(motion.Data) != 10 {
				t.Fatalf("SPICE motion = %+v", motion)
			}
			dx := int32(binary.LittleEndian.Uint32(motion.Data[0:4]))
			dy := int32(binary.LittleEndian.Uint32(motion.Data[4:8]))
			if dx != 10 || dy != 5 {
				t.Fatalf("SPICE motion = %d,%d, want 10,5", dx, dy)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("pointer did not reach the real SPICE server")
		}
		sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpClose})
	})
}

var _ = context.Background
var _ = desktop.ButtonLeft
var _ = io.EOF
