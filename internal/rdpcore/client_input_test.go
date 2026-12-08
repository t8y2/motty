package rdp

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/pdu"
	"motty/internal/rdpcore/protocol/tpkt"
)

// TestSendKeyboardMarksARepeatAsAKeyAlreadyDown pins the wire flag that makes
// the server repeat a held key. A server does not repeat one by itself, so a
// repeat without KBD_FLAGS_DOWN is dropped there and the key types once.
func TestSendKeyboardMarksARepeatAsAKeyAlreadyDown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	clientConn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()
	serverConn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer serverConn.Close()
	deadline := time.Now().Add(3 * time.Second)
	clientConn.SetDeadline(deadline)
	serverConn.SetDeadline(deadline)

	client := &Client{
		userChannelID: 1002, ioChannelID: 1003, state: StateConnected,
		tpktConn: tpkt.NewConn(clientConn, discardLogger),
	}
	reader := tpkt.NewConn(serverConn, discardLogger)

	check := func(scancode uint16, pressed, repeat bool, wantFlags, wantCode uint16) {
		t.Helper()
		if err := client.SendKeyboard(scancode, pressed, repeat); err != nil {
			t.Fatalf("send %#x: %v", scancode, err)
		}
		packet, err := reader.Read()
		if err != nil {
			t.Fatalf("read %#x: %v", scancode, err)
		}
		if len(packet) < pdu.ScancodeEventSize {
			t.Fatalf("packet for %#x is %d bytes, want at least an input event", scancode, len(packet))
		}
		event := packet[len(packet)-pdu.ScancodeEventSize:]
		if got := binary.LittleEndian.Uint16(event[4:6]); got != pdu.InputScancode {
			t.Errorf("%#x: event type = %#x, want a scancode", scancode, got)
		}
		if got := binary.LittleEndian.Uint16(event[6:8]); got != wantFlags {
			t.Errorf("%#x: flags = %#x, want %#x", scancode, got, wantFlags)
		}
		if got := binary.LittleEndian.Uint16(event[8:10]); got != wantCode {
			t.Errorf("%#x: key code = %#x, want %#x", scancode, got, wantCode)
		}
	}

	check(0x1E, true, false, 0, 0x1E)
	check(0x1E, true, true, pdu.KbdFlagsDown, 0x1E)
	check(0x1E, false, false, pdu.KbdFlagsRelease, 0x1E)
	// An extended key keeps its flag and sheds the 0xE0 prefix in the code.
	check(0xE047, true, true, pdu.KbdFlagsDown|pdu.KbdFlagsExtended, 0x47)
}

// TestSendMouseXCarriesTheSideButtons pins the extended mouse event the X1/X2
// buttons go in: a TS_POINTER_EVENT names only three buttons, so a server sees
// the side buttons only as a TS_POINTERX_EVENT with the X flags.
func TestSendMouseXCarriesTheSideButtons(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	clientConn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()
	serverConn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer serverConn.Close()
	deadline := time.Now().Add(3 * time.Second)
	clientConn.SetDeadline(deadline)
	serverConn.SetDeadline(deadline)

	client := &Client{
		userChannelID: 1002, ioChannelID: 1003, state: StateConnected,
		tpktConn: tpkt.NewConn(clientConn, discardLogger),
	}
	reader := tpkt.NewConn(serverConn, discardLogger)

	for _, press := range []bool{true, false} {
		flags := pdu.PtrXFlagsButton1
		if press {
			flags |= pdu.PtrXFlagsDown
		}
		if err := client.SendMouseX(640, 480, flags); err != nil {
			t.Fatalf("send (press %v): %v", press, err)
		}
		packet, err := reader.Read()
		if err != nil {
			t.Fatalf("read (press %v): %v", press, err)
		}
		if len(packet) < pdu.MouseXEventSize {
			t.Fatalf("packet is %d bytes, want at least an input event", len(packet))
		}
		event := packet[len(packet)-pdu.MouseXEventSize:]
		if got := binary.LittleEndian.Uint16(event[4:6]); got != pdu.InputMouseX {
			t.Errorf("press %v: event type = %#x, want an extended mouse event", press, got)
		}
		if got := binary.LittleEndian.Uint16(event[6:8]); got != flags {
			t.Errorf("press %v: flags = %#x, want %#x", press, got, flags)
		}
		x, y := binary.LittleEndian.Uint16(event[8:10]), binary.LittleEndian.Uint16(event[10:12])
		if x != 640 || y != 480 {
			t.Errorf("press %v: position = %d,%d, want 640,480", press, x, y)
		}
	}
}

// TestSendUnicodeEncodesUnicodeKeyboardEvents pins the wire format of
// TS_UNICODE_KEYBOARD_EVENT (MS-RDPBCGR 2.2.8.1.1.3.1.1.2) for press, repeat,
// and release.
func TestSendUnicodeEncodesUnicodeKeyboardEvents(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	clientConn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()
	serverConn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer serverConn.Close()
	deadline := time.Now().Add(3 * time.Second)
	clientConn.SetDeadline(deadline)
	serverConn.SetDeadline(deadline)

	client := &Client{
		userChannelID: 1002, ioChannelID: 1003, state: StateConnected,
		tpktConn: tpkt.NewConn(clientConn, discardLogger),
	}
	reader := tpkt.NewConn(serverConn, discardLogger)

	check := func(codepoint uint16, pressed, repeat bool, wantFlags uint16) {
		t.Helper()
		if err := client.SendUnicode(codepoint, pressed, repeat); err != nil {
			t.Fatalf("send %#x: %v", codepoint, err)
		}
		packet, err := reader.Read()
		if err != nil {
			t.Fatalf("read %#x: %v", codepoint, err)
		}
		if len(packet) < pdu.UnicodeEventSize {
			t.Fatalf("packet for %#x is %d bytes, want at least an input event", codepoint, len(packet))
		}
		event := packet[len(packet)-pdu.UnicodeEventSize:]
		if got := binary.LittleEndian.Uint16(event[4:6]); got != pdu.InputUnicode {
			t.Errorf("%#x: event type = %#x, want InputUnicode (%#x)", codepoint, got, pdu.InputUnicode)
		}
		if got := binary.LittleEndian.Uint16(event[6:8]); got != wantFlags {
			t.Errorf("%#x: flags = %#x, want %#x", codepoint, got, wantFlags)
		}
		if got := binary.LittleEndian.Uint16(event[8:10]); got != codepoint {
			t.Errorf("%#x: unicodeCode = %#x, want %#x", codepoint, got, codepoint)
		}
		if got := binary.LittleEndian.Uint16(event[10:12]); got != 0 {
			t.Errorf("%#x: pad = %#x, want 0", codepoint, got)
		}
	}

	check('é', true, false, 0)
	check('é', true, true, pdu.KbdFlagsDown)
	check('é', false, false, pdu.KbdFlagsRelease)
	check(0x4E16, true, false, 0)
	check(0x4E16, false, false, pdu.KbdFlagsRelease)
}
