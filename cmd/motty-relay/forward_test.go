package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// forwardTestServer serves the forwarding endpoint over a real WebSocket.
func forwardTestServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	t.Setenv("MOTTY_PUBLIC_HOST", "")
	t.Setenv("MOTTY_SECURE_COOKIES", "0")
	login, err := newAuth("127.0.0.1:0", "", "test-token")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(login.wrap(forwardHandler(login.upgrader(), "test-token")))
	t.Cleanup(server.Close)
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	return server, wsURL + "/forward?token=test-token"
}

// listenForward asks the bridge to bind address and returns the bound one.
func listenForward(t *testing.T, conn *websocket.Conn, address string) string {
	t.Helper()
	request, _ := json.Marshal(forwardRequest{Listen: address})
	if err := conn.WriteMessage(websocket.TextMessage, request); err != nil {
		t.Fatalf("write listen request: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	kind, message, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read listen reply: %v", err)
	}
	if kind != websocket.TextMessage {
		t.Fatalf("listen reply kind = %d, want text", kind)
	}
	var reply forwardReply
	if err := json.Unmarshal(message, &reply); err != nil {
		t.Fatalf("decode listen reply: %v", err)
	}
	if reply.Error != "" {
		t.Fatalf("relay refused the listener: %s", reply.Error)
	}
	if reply.Listening == "" {
		t.Fatal("relay answered no listening address")
	}
	_ = conn.SetReadDeadline(time.Time{})
	return reply.Listening
}

// readFrame reads one binary frame and returns its kind, stream and payload.
func readFrame(t *testing.T, conn *websocket.Conn) (byte, uint32, []byte) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	kind, frame, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	if kind != websocket.BinaryMessage || len(frame) < 5 {
		t.Fatalf("frame kind = %d, length = %d; want a binary frame", kind, len(frame))
	}
	return frame[0], binary.BigEndian.Uint32(frame[1:5]), frame[5:]
}

func writeFrame(t *testing.T, conn *websocket.Conn, kind byte, id uint32, payload []byte) {
	t.Helper()
	frame := make([]byte, 5+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:5], id)
	copy(frame[5:], payload)
	if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

// TestForwardBridgeCarriesAStream checks the whole path a forward uses: the
// page asks for a listener, a program connects to it, and both byte directions
// arrive, with the page's end-of-stream closing the accepted connection.
func TestForwardBridgeCarriesAStream(t *testing.T) {
	server, wsURL := forwardTestServer(t)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatalf("dial bridge: %v", err)
	}
	defer conn.Close()

	address := listenForward(t, conn, "127.0.0.1:0")
	program, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatalf("dial forwarded listener %s: %v", address, err)
	}
	defer program.Close()

	kind, id, _ := readFrame(t, conn)
	if kind != forwardOpen {
		t.Fatalf("first frame kind = %d, want open", kind)
	}

	// The program's bytes reach the page.
	if _, err := program.Write([]byte("hello")); err != nil {
		t.Fatalf("write from program: %v", err)
	}
	kind, gotID, payload := readFrame(t, conn)
	if kind != forwardData || gotID != id || string(payload) != "hello" {
		t.Fatalf("got kind %d id %d payload %q; want data %d %q", kind, gotID, payload, id, "hello")
	}

	// The page's bytes reach the program.
	writeFrame(t, conn, forwardData, id, []byte("world"))
	_ = program.SetReadDeadline(time.Now().Add(5 * time.Second))
	received := make([]byte, 5)
	if _, err := io.ReadFull(program, received); err != nil {
		t.Fatalf("read in program: %v", err)
	}
	if string(received) != "world" {
		t.Fatalf("program read %q, want %q", received, "world")
	}

	// The page's close ends the program's connection.
	writeFrame(t, conn, forwardClose, id, nil)
	_ = program.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := program.Read(received); err == nil {
		t.Fatal("the accepted connection stayed open after the page closed the stream")
	}
}

// TestForwardBridgeClosesTheListenerWithItsSocket checks that a page that goes
// away takes its listener with it, so a closed tab leaves no port bound.
func TestForwardBridgeClosesTheListenerWithItsSocket(t *testing.T) {
	server, wsURL := forwardTestServer(t)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatalf("dial bridge: %v", err)
	}
	address := listenForward(t, conn, "127.0.0.1:0")
	if err := conn.Close(); err != nil {
		t.Fatalf("close bridge: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		probe, err := net.DialTimeout("tcp", address, time.Second)
		if err != nil {
			return // the port is gone, as it must be
		}
		_ = probe.Close()
		if time.Now().After(deadline) {
			t.Fatalf("listener %s stayed bound after its page went away", address)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
