package main

import (
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"motty/internal/desktop"
	"motty/internal/desktopremote"
)

// TestLiveDesktopRDPAgainstRealServer connects the relay's /desktop service to
// a real RDP server (for example xrdp from tools/live/rdp_live.sh docker):
//
//	MOTTY_RELAY_RDP_ADDR=127.0.0.1:3389
//	MOTTY_RELAY_RDP_USER=motty
//	MOTTY_RELAY_RDP_PASSWORD=motty-pw
//
// It verifies the relay's real protocol stack: handshake (including the
// certificate question answered over the socket), a non-uniform framebuffer
// reaching the page, and pointer/keyboard input reaching the session without
// ending it.
func TestLiveDesktopRDPAgainstRealServer(t *testing.T) {
	address := os.Getenv("MOTTY_RELAY_RDP_ADDR")
	if address == "" {
		t.Skip("MOTTY_RELAY_RDP_ADDR not set")
	}
	user := os.Getenv("MOTTY_RELAY_RDP_USER")
	password := os.Getenv("MOTTY_RELAY_RDP_PASSWORD")
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	port := 0
	for _, ch := range portText {
		port = port*10 + int(ch-'0')
	}
	conn, cleanup := realDesktopConn(t, &desktopService{})
	defer cleanup()
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpOpen, Request: &desktopremote.Request{
		Protocol: "rdp", Address: host, Port: port, Username: user,
		Width: 1024, Height: 768, Encrypted: true, Clipboard: true,
	}})
	var ready bool
	var width, height int
	updates := 0
	asks := []string{}
	var screen []byte
	colors := func() int {
		seen := map[uint32]struct{}{}
		for i := 0; i+3 < len(screen) && len(seen) < 64; i += 4 {
			seen[uint32(screen[i])|uint32(screen[i+1])<<8|uint32(screen[i+2])<<16] = struct{}{}
		}
		return len(seen)
	}
	done := func() bool { return ready && width > 0 && colors() >= 16 }
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read desktop websocket: %v (ready=%v %dx%d updates=%d colors=%d asks=%v)", err, ready, width, height, updates, colors(), asks)
		}
		if kind == websocket.BinaryMessage {
			header, ok := desktopremote.DecodeFrameHeader(data)
			if !ok {
				t.Fatal("bad binary frame")
			}
			if header.Kind == desktopremote.FrameResize {
				width, height = header.Width, header.Height
				screen = make([]byte, width*height*4)
			}
			if header.Kind == desktopremote.FrameUpdate {
				updates++
			}
			if header.Kind == desktopremote.FrameUpdate && header.Width > 0 && header.Height > 0 && width > 0 {
				pix := data[header.PixelsOffset:]
				for row := 0; row < header.Height; row++ {
					dst := ((header.Y+row)*width + header.X) * 4
					if dst < 0 || dst+header.Width*4 > len(screen) || row*header.Width*4+header.Width*4 > len(pix) {
						break
					}
					copy(screen[dst:dst+header.Width*4], pix[row*header.Width*4:row*header.Width*4+header.Width*4])
				}
			}
			if done() {
				break
			}
			continue
		}
		var message desktopremote.Message
		if json.Unmarshal(data, &message) != nil {
			t.Fatal("bad control message")
		}
		switch message.Op {
		case desktopremote.OpReady:
			if message.Info == nil || message.Info.Protocol != "RDP" {
				t.Fatalf("ready info = %+v", message.Info)
			}
			ready = true
		case desktopremote.OpAsk:
			if message.Ask != nil {
				asks = append(asks, message.Ask.Kind)
			}
			answer := desktopremote.Answer{}
			if message.Ask != nil {
				switch message.Ask.Kind {
				case desktopremote.AskPassword:
					answer.Password = password
				case desktopremote.AskCredentials:
					answer.Username, answer.Password = user, password
				case desktopremote.AskCertificate, desktopremote.AskServerKey:
					answer.Accept, answer.Save = true, true
				default:
					answer.Error = "unsupported question"
				}
			}
			sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpAnswer, ID: message.ID, Answer: &answer})
		case desktopremote.OpFailed:
			t.Fatalf("RDP failed: %s", message.Error)
		case desktopremote.OpEnded:
			t.Fatalf("RDP ended: %s", message.Error)
		}
		if done() {
			break
		}
	}
	if !ready || width == 0 || colors() < 16 {
		t.Fatalf("no real RDP picture reached the page: ready=%v %dx%d colors=%d", ready, width, height, colors())
	}
	// Input: click into the middle, type a command, and confirm the session
	// stays alive and still delivers frames.
	sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpPointer, X: width / 2, Y: height / 2, Buttons: 0})
	sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpPointer, X: width / 2, Y: height / 2, Buttons: 1})
	sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpPointer, X: width / 2, Y: height / 2, Buttons: 0})
	sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpText, Text: "echo relay-rdp"})
	sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpKey, Key: &desktop.KeyEvent{Key: desktop.KeyEnter, Down: true}})
	sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpKey, Key: &desktop.KeyEvent{Key: desktop.KeyEnter, Down: false}})
	// Wait for another binary update after the input, proving the live session
	// still operates.
	gotUpdate := false
	after := time.Now().Add(15 * time.Second)
	_ = conn.SetReadDeadline(after.Add(5 * time.Second))
	for time.Now().Before(after) && !gotUpdate {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("connection ended after input: %v", err)
		}
		if kind == websocket.BinaryMessage {
			if header, ok := desktopremote.DecodeFrameHeader(data); ok && header.Kind == desktopremote.FrameUpdate {
				gotUpdate = true
			}
			continue
		}
		var message desktopremote.Message
		if json.Unmarshal(data, &message) == nil && (message.Op == desktopremote.OpEnded || message.Op == desktopremote.OpFailed) {
			t.Fatalf("session ended after input: %s", message.Error)
		}
	}
	if !gotUpdate {
		t.Fatal("no framebuffer update after input")
	}
	sendDesktop(t, conn, desktopremote.Message{Op: desktopremote.OpClose})
}

var _ = strings.TrimSpace
