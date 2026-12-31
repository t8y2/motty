package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"motty/internal/desktop"
	"motty/internal/desktopremote"
)

type fakeDesktop struct {
	notify func()
	done   chan struct{}

	mu        sync.Mutex
	closed    bool
	pointer   [2]int
	buttons   desktop.Buttons
	wheel     desktop.Wheel
	key       *desktop.KeyEvent
	text      string
	clipboard string
	active    bool
	quality   int
	encoding  desktop.Encoding
	shared    *bool
	nextCopy  bool
	refreshed bool
	lockKeys  desktop.LockKeys
	bells     int
}

func newFakeDesktop(notify func()) *fakeDesktop {
	return &fakeDesktop{notify: notify, done: make(chan struct{}), bells: 1}
}

func (s *fakeDesktop) Info() desktop.Info {
	return desktop.Info{Protocol: "VNC", Name: "fake", Encrypted: true}
}
func (s *fakeDesktop) Size() (int, int) { return 2, 1 }
func (s *fakeDesktop) Present(dst desktop.Presenter) bool {
	dst.Resize(2, 1)
	dst.Update(0, 0, 2, 1, []byte{1, 2, 3, 0, 4, 5, 6, 0}, 8)
	return true
}
func (s *fakeDesktop) Snapshot(dst []byte) ([]byte, int, int) { return dst, 0, 0 }
func (s *fakeDesktop) Done() <-chan struct{}                  { return s.done }
func (s *fakeDesktop) Err() error                             { return nil }
func (s *fakeDesktop) SendPointer(x, y int, buttons desktop.Buttons) error {
	s.mu.Lock()
	s.pointer, s.buttons = [2]int{x, y}, buttons
	s.mu.Unlock()
	return nil
}
func (s *fakeDesktop) SendWheel(x, y int, wheel desktop.Wheel, buttons desktop.Buttons) error {
	s.mu.Lock()
	s.wheel = wheel
	s.mu.Unlock()
	return nil
}
func (s *fakeDesktop) SendKey(event desktop.KeyEvent) error {
	s.mu.Lock()
	s.key = &event
	s.mu.Unlock()
	return nil
}
func (s *fakeDesktop) SendText(text string) error {
	s.mu.Lock()
	s.text = text
	s.mu.Unlock()
	return nil
}
func (s *fakeDesktop) SetClipboard(text string) error {
	s.mu.Lock()
	s.clipboard = text
	s.mu.Unlock()
	return nil
}
func (s *fakeDesktop) RemoteClipboard() (string, bool) { return "remote", true }
func (s *fakeDesktop) Bells() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.bells
	s.bells = 0
	return n
}
func (s *fakeDesktop) SetActive(active bool) {
	s.mu.Lock()
	s.active = active
	s.mu.Unlock()
}
func (s *fakeDesktop) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.done)
	}
	s.mu.Unlock()
	return nil
}
func (s *fakeDesktop) RefreshFrame() error {
	s.mu.Lock()
	s.refreshed = true
	s.mu.Unlock()
	return nil
}

func (s *fakeDesktop) SetQuality(depth int, encoding desktop.Encoding) error {
	s.mu.Lock()
	s.quality, s.encoding = depth, encoding
	s.mu.Unlock()
	return nil
}
func (s *fakeDesktop) SetClipboardSharing(shared bool) {
	s.mu.Lock()
	s.shared = &shared
	s.mu.Unlock()
}
func (s *fakeDesktop) ShareNextClipboardCopy() {
	s.mu.Lock()
	s.nextCopy = true
	s.mu.Unlock()
}
func (s *fakeDesktop) SyncLockKeys(keys desktop.LockKeys) error {
	s.mu.Lock()
	s.lockKeys = keys
	s.mu.Unlock()
	return nil
}

func TestRelayDesktopOptionsCarryAlternateShell(t *testing.T) {
	options := relayDesktopOptions(desktopremote.Request{Protocol: "rdp", AlternateShell: "sso OTP:123456"}, desktopremote.AskFuncs{}, nil)
	if options.AlternateShell != "sso OTP:123456" {
		t.Fatalf("relay alternate shell = %q, want %q", options.AlternateShell, "sso OTP:123456")
	}
}

func TestRelayDesktopOptionsCarryShowLocalPointer(t *testing.T) {
	options := relayDesktopOptions(desktopremote.Request{Protocol: "vnc", ShowLocalPointer: true}, desktopremote.AskFuncs{}, nil)
	if !options.ShowLocalPointer {
		t.Fatal("relay desktop options dropped the local pointer switch")
	}
}

func TestDesktopServiceRunsProtocolOnRelay(t *testing.T) {
	var opened *fakeDesktop
	service := &desktopService{
		Open: func(ctx context.Context, request desktopremote.Request, ask desktopremote.AskFuncs, notify func()) (desktop.Session, error) {
			if request.Address != "127.0.0.1" || request.Port != 5900 || request.Protocol != "vnc" {
				t.Errorf("open request = %+v", request)
			}
			password, err := ask.AskPassword()
			if err != nil {
				return nil, err
			}
			if password != "secret" {
				t.Errorf("password = %q", password)
			}
			opened = newFakeDesktop(notify)
			return opened, nil
		},
	}
	server := httptest.NewServer(service)
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))

	send := func(message desktopremote.Message) {
		data, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
			t.Fatal(err)
		}
	}
	send(desktopremote.Message{Op: desktopremote.OpOpen, Request: &desktopremote.Request{
		Protocol: "vnc", Address: "127.0.0.1", Port: 5900, Width: 1024,
	}})
	// Answer the password the relay-side handshake asks for.
	var passwordAsk uint64
	for passwordAsk == 0 {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var message desktopremote.Message
		if err := json.Unmarshal(data, &message); err != nil {
			t.Fatal(err)
		}
		if message.Op == desktopremote.OpAsk && message.Ask != nil && message.Ask.Kind == desktopremote.AskPassword {
			passwordAsk = message.ID
		}
	}
	send(desktopremote.Message{Op: desktopremote.OpAnswer, ID: passwordAsk, Answer: &desktopremote.Answer{Password: "secret"}})

	// Ready info and the initial resized picture arrive.
	var ready bool
	var resize, update bool
	for !(ready && resize && update) {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.TextMessage {
			var message desktopremote.Message
			if json.Unmarshal(data, &message) != nil {
				t.Fatal(err)
			}
			if message.Op == desktopremote.OpReady && message.Info != nil && message.Info.Protocol == "VNC" {
				if !message.CanRefreshFrame {
					t.Fatal("relay did not advertise the session's refresh capability")
				}
				ready = true
			}
			continue
		}
		header, ok := desktopremote.DecodeFrameHeader(data)
		if !ok {
			t.Fatalf("bad frame header")
		}
		if header.Kind == desktopremote.FrameResize && header.Width == 2 && header.Height == 1 {
			resize = true
		}
		if header.Kind == desktopremote.FrameUpdate && len(data[header.PixelsOffset:]) == 8 {
			update = true
		}
	}

	// Input and controls are forwarded to the relay-side session.
	send(desktopremote.Message{Op: desktopremote.OpPointer, X: 12, Y: 34, Buttons: desktop.ButtonLeft})
	send(desktopremote.Message{Op: desktopremote.OpWheel, X: 1, Y: 2, Wheel: desktop.Wheel{Y: 3}})
	event := desktop.KeyEvent{Key: desktop.KeyEnter, Down: true}
	send(desktopremote.Message{Op: desktopremote.OpKey, Key: &event})
	send(desktopremote.Message{Op: desktopremote.OpText, Text: "typed"})
	send(desktopremote.Message{Op: desktopremote.OpSetClipboard, Text: "copied"})
	send(desktopremote.Message{Op: desktopremote.OpActive, Active: true})
	send(desktopremote.Message{Op: desktopremote.OpRefreshFrame})
	send(desktopremote.Message{Op: desktopremote.OpQuality, ColorDepth: 16, Encoding: desktop.EncodingHextile})
	send(desktopremote.Message{Op: desktopremote.OpShared, Shared: true})
	send(desktopremote.Message{Op: desktopremote.OpShared, Shared: true, KeepLocal: true})
	send(desktopremote.Message{Op: desktopremote.OpLockKeys, LockKeys: desktop.LockKeys{CapsLock: true}})

	deadline := time.Now().Add(5 * time.Second)
	for {
		opened.mu.Lock()
		done := opened.pointer == [2]int{12, 34} && opened.buttons == desktop.ButtonLeft &&
			opened.wheel == (desktop.Wheel{Y: 3}) && opened.key != nil && opened.key.Key == desktop.KeyEnter &&
			opened.text == "typed" && opened.clipboard == "copied" && opened.active &&
			opened.refreshed && opened.quality == 16 && opened.encoding == desktop.EncodingHextile &&
			opened.shared != nil && *opened.shared && opened.nextCopy && opened.lockKeys.CapsLock
		opened.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("input did not reach the relay-side session")
		}
		time.Sleep(10 * time.Millisecond)
	}
	send(desktopremote.Message{Op: desktopremote.OpClose})
	select {
	case <-opened.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("closing the page did not close the relay-side session")
	}
}

func TestTheRelayReportsTheBrowsersTimeZone(t *testing.T) {
	at := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name   string
		offset int
	}{
		{"Asia/Shanghai", 8 * 3600},
		{"America/New_York", -4 * 3600},
		// Not said, or not known: UTC, never the relay's own zone.
		{"", 0},
		{"Nowhere/Atlantis", 0},
	} {
		_, offset := at.In(relayTimeZone(c.name)()).Zone()
		if offset != c.offset {
			t.Errorf("%q: offset %d, want %d", c.name, offset, c.offset)
		}
	}
}
