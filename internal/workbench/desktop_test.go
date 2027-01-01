package workbench

import (
	"crypto/des"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// vncFixture is a loopback server that speaks RFB 3.8 with a password, draws a
// 200x100 desktop and records what the client sends. It stands in for the
// network only: the application side is the real thing (the RFB client, the
// session, the tab); real servers are exercised by tools/live/vnc_live.sh.
type vncFixture struct {
	listener net.Listener
	mu       sync.Mutex
	messages [][]byte // client input messages: pointer (6 bytes) and key (8 bytes)
	accepted int
	conns    []net.Conn
	// ard makes the fixture authenticate the account instead of a VNC password,
	// as macOS Screen Sharing does by default.
	ard    bool
	noAuth bool // advertise only RFB security type None
	// screens, when set, is the layout the server describes with an
	// ExtendedDesktopSize rectangle before its picture: each screen as x, y,
	// width and height in the 200x100 desktop.
	screens [][4]int
	// displays, when set, makes the fixture speak macOS Screen Sharing's
	// DisplayInfo2: the 200x100 desktop is their combined picture and it
	// switches on SetDisplay.
	displays []fixtureDisplay
	// setDisplays are the SetDisplay client messages the fixture received.
	setDisplays [][]byte
	// requests are the FramebufferUpdateRequests the client sent.
	requests []updateRequest
}

// fixtureDisplay is one display of a fixture's macOS Screen Sharing desktop.
type fixtureDisplay struct {
	id                  uint32
	x, y, width, height int
	main                bool
}

// updateRequest is a FramebufferUpdateRequest the client sent.
type updateRequest struct {
	incremental         bool
	x, y, width, height int
}

func startVNCFixture(t *testing.T, password string) *vncFixture {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &vncFixture{listener: listener}
	t.Cleanup(func() {
		listener.Close()
		fixture.mu.Lock()
		for _, conn := range fixture.conns {
			conn.Close()
		}
		fixture.mu.Unlock()
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fixture.mu.Lock()
			fixture.accepted++
			fixture.conns = append(fixture.conns, conn)
			fixture.mu.Unlock()
			go fixture.serve(conn, password)
		}
	}()
	return fixture
}

// startARDFixture is the loopback server macOS Screen Sharing stands in for: it
// authenticates a system account (Apple Remote Desktop authentication) instead
// of a VNC password.
func startARDFixture(t *testing.T) *vncFixture {
	t.Helper()
	fixture := startVNCFixture(t, "")
	fixture.ard = true
	return fixture
}

func (fixture *vncFixture) serve(conn net.Conn, password string) {
	defer conn.Close()
	read := func(n int) []byte {
		buffer := make([]byte, n)
		if _, err := io.ReadFull(conn, buffer); err != nil {
			return nil
		}
		return buffer
	}
	conn.Write([]byte("RFB 003.008\n"))
	if read(12) == nil {
		return
	}
	if fixture.ard {
		if !fixture.authenticateARD(conn, read) {
			return
		}
	} else if fixture.noAuth {
		conn.Write([]byte{1, 1})
		if choice := read(1); choice == nil || choice[0] != 1 {
			return
		}
		conn.Write([]byte{0, 0, 0, 0})
	} else {
		conn.Write([]byte{1, 2})
		read(1)
		challenge := [16]byte{9, 8, 7, 6, 5, 4, 3, 2, 1, 0, 1, 2, 3, 4, 5, 6}
		conn.Write(challenge[:])
		got := read(16)
		if got == nil {
			return
		}

		if !rfbResponseMatches(challenge, password, got) {
			conn.Write([]byte{0, 0, 0, 1, 0, 0, 0, 4, 'n', 'o', 'p', 'e'})
			return
		}
		conn.Write([]byte{0, 0, 0, 0})
	}
	read(1)
	init := []byte{0, 200, 0, 100, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 4}
	conn.Write(append(init, "test"...))
	read(20)
	header := read(4)
	if header == nil {
		return
	}
	read(4 * int(binary.BigEndian.Uint16(header[2:])))
	drawn, described := false, false
	appleDescribed, shown := false, uint32(0)
	for {
		kind := read(1)
		if kind == nil {
			return
		}
		switch kind[0] {
		case 3:
			request := read(9)
			if request == nil {
				return
			}
			fixture.recordRequest(append(kind, request...))
			if len(fixture.displays) > 0 {
				if !appleDescribed {
					appleDescribed = true
					conn.Write(fixtureDisplayInfo(200, 100, 0xFFFFFFFF, fixture.displays))
					continue
				}
				if request[0] == 0 { // non-incremental: the picture of what is shown
					conn.Write(fixtureApplePicture(fixture.displays, shown))
				}
				continue
			}
			if len(fixture.screens) > 0 && !described {
				described = true
				layout := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 200, 0, 100, 0xff, 0xff, 0xfe, 0xcc}
				layout = append(layout, byte(len(fixture.screens)), 0, 0, 0)
				for index, screen := range fixture.screens {
					layout = binary.BigEndian.AppendUint32(layout, uint32(index+1))
					layout = binary.BigEndian.AppendUint16(layout, uint16(screen[0]))
					layout = binary.BigEndian.AppendUint16(layout, uint16(screen[1]))
					layout = binary.BigEndian.AppendUint16(layout, uint16(screen[2]))
					layout = binary.BigEndian.AppendUint16(layout, uint16(screen[3]))
					layout = append(layout, 0, 0, 0, 0)
				}
				conn.Write(layout)
				continue
			}
			// A server that describes screens keeps answering a client asking for
			// the whole desktop with an empty update, so that the client, which
			// keeps one request outstanding, sends the next one after it chooses
			// a screen. Once it asks for a part, the answers stop.
			if drawn && len(fixture.screens) > 0 && request[0] == 1 &&
				binary.BigEndian.Uint16(request[1:]) == 0 && binary.BigEndian.Uint16(request[3:]) == 0 &&
				binary.BigEndian.Uint16(request[5:]) == 200 && binary.BigEndian.Uint16(request[7:]) == 100 {
				conn.Write([]byte{0, 0, 0, 0})
				continue
			}
			if !drawn {
				drawn = true
				update := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 200, 0, 100, 0, 0, 0, 0}
				// The left half is blue 200, the right half blue 100.
				for range 100 {
					for x := 0; x < 200; x++ {
						blue := byte(200)
						if x >= 100 {
							blue = 100
						}
						update = append(update, blue, 100, 20, 0)
					}
				}
				conn.Write(update)
			}
		case 5:
			message := append(kind, read(5)...)
			fixture.record(message)
		case 4:
			message := append(kind, read(7)...)
			fixture.record(message)
		case 0x0d:
			message := append(kind, read(7)...)
			if len(message) < 8 {
				return
			}
			fixture.mu.Lock()
			fixture.setDisplays = append(fixture.setDisplays, message)
			fixture.mu.Unlock()
			if message[1] != 0 {
				shown = 0
				conn.Write(fixtureDisplayInfo(200, 100, 0xFFFFFFFF, fixture.displays))
				continue
			}
			shown = binary.BigEndian.Uint32(message[4:])
			for _, display := range fixture.displays {
				if display.id == shown {
					conn.Write(fixtureDisplayInfo(display.width, display.height, shown, fixture.displays))
					break
				}
			}
		default:
			return
		}
	}
}

// fixtureDisplayInfo is a FramebufferUpdate with a DisplayInfo2 rectangle.
func fixtureDisplayInfo(width, height int, shown uint32, displays []fixtureDisplay) []byte {
	body := make([]byte, 20, 20+56*len(displays))
	binary.BigEndian.PutUint16(body[0:], 1)
	binary.BigEndian.PutUint16(body[6:], uint16(width))
	binary.BigEndian.PutUint16(body[8:], uint16(height))
	binary.BigEndian.PutUint32(body[10:], shown)
	binary.BigEndian.PutUint16(body[18:], uint16(len(displays)))
	for _, display := range displays {
		var entry [56]byte
		binary.BigEndian.PutUint32(entry[16:], display.id)
		binary.BigEndian.PutUint16(entry[20:], uint16(display.height))
		binary.BigEndian.PutUint16(entry[22:], uint16(display.width))
		binary.BigEndian.PutUint16(entry[28:], uint16(display.y))
		binary.BigEndian.PutUint16(entry[30:], uint16(display.x))
		binary.BigEndian.PutUint16(entry[32:], uint16(display.y+display.height))
		binary.BigEndian.PutUint16(entry[34:], uint16(display.x+display.width))
		if display.main {
			binary.BigEndian.PutUint32(entry[36:], 1)
		}
		body = append(body, entry[:]...)
	}
	update := []byte{0, 0, 0, 1, 0, 0, 0, 0, byte(width >> 8), byte(width), byte(height >> 8), byte(height), 0, 0, 0x04, 0x51}
	update = binary.BigEndian.AppendUint16(update, uint16(len(body)))
	return append(update, body...)
}

// fixtureApplePicture is a raw FramebufferUpdate of the combined 200x100
// picture, or of the chosen display's rectangle in it, whose framebuffer is
// the display itself at 0,0. The left half is blue 200 and the right half
// blue 100.
func fixtureApplePicture(displays []fixtureDisplay, shown uint32) []byte {
	sourceX, width, height := 0, 200, 100
	for _, display := range displays {
		if display.id == shown {
			sourceX, width, height = display.x, display.width, display.height
			break
		}
	}
	update := []byte{0, 0, 0, 1, 0, 0, 0, 0, byte(width >> 8), byte(width), byte(height >> 8), byte(height), 0, 0, 0, 0}
	for row := 0; row < height; row++ {
		for column := 0; column < width; column++ {
			blue := byte(200)
			if sourceX+column >= 100 {
				blue = 100
			}
			update = append(update, blue, 100, 20, 0)
		}
	}
	return update
}

// authenticateARD answers Apple Remote Desktop authentication (RFB security type
// 30) the way macOS does: it offers its Diffie-Hellman parameters, takes the
// encrypted account and the client's public key, and accepts them.
func (fixture *vncFixture) authenticateARD(conn net.Conn, read func(int) []byte) bool {
	if _, err := conn.Write([]byte{1, 30}); err != nil {
		return false
	}
	if choice := read(1); choice == nil || choice[0] != 30 {
		return false
	}
	parameters := make([]byte, 4+2*128)
	binary.BigEndian.PutUint16(parameters[0:], 2)
	binary.BigEndian.PutUint16(parameters[2:], 128)
	prime := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 1023), big.NewInt(1))
	prime.FillBytes(parameters[4:132])
	big.NewInt(2).FillBytes(parameters[132:])
	if _, err := conn.Write(parameters); err != nil {
		return false
	}
	if read(2*128) == nil {
		return false
	}
	_, err := conn.Write([]byte{0, 0, 0, 0})
	return err == nil
}

// typedText is the ASCII text of the key presses the client sent, with Return
// written as a carriage return.
func (fixture *vncFixture) typedText() string {
	var out strings.Builder
	for _, message := range fixture.got() {
		if len(message) != 8 || message[0] != 4 || message[1] == 0 {
			continue
		}
		switch keysym := binary.BigEndian.Uint32(message[4:]); keysym {
		case 0xff0d:
			out.WriteByte('\r')
		default:
			if keysym < 0x80 {
				out.WriteByte(byte(keysym))
			}
		}
	}
	return out.String()
}

func (fixture *vncFixture) recordRequest(message []byte) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.requests = append(fixture.requests, updateRequest{
		incremental: message[1] == 1,
		x:           int(binary.BigEndian.Uint16(message[2:])),
		y:           int(binary.BigEndian.Uint16(message[4:])),
		width:       int(binary.BigEndian.Uint16(message[6:])),
		height:      int(binary.BigEndian.Uint16(message[8:])),
	})
}

func (fixture *vncFixture) gotRequests() []updateRequest {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	return append([]updateRequest(nil), fixture.requests...)
}

func (fixture *vncFixture) gotSetDisplays() [][]byte {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	out := make([][]byte, len(fixture.setDisplays))
	for index, message := range fixture.setDisplays {
		out[index] = append([]byte(nil), message...)
	}
	return out
}

func (fixture *vncFixture) record(message []byte) {
	fixture.mu.Lock()
	fixture.messages = append(fixture.messages, message)
	fixture.mu.Unlock()
}

func (fixture *vncFixture) got() [][]byte {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	return append([][]byte(nil), fixture.messages...)
}

// rfbResponseMatches checks the client's answer to a VNC authentication
// challenge with an independent implementation of the scheme: DES under the
// password's first eight bytes, each byte's bits reversed.
func rfbResponseMatches(challenge [16]byte, password string, response []byte) bool {
	var key [8]byte
	copy(key[:], password)
	for index, value := range key {
		var reversed byte
		for bit := 0; bit < 8; bit++ {
			reversed |= (value >> bit & 1) << (7 - bit)
		}
		key[index] = reversed
	}
	block, err := des.NewCipher(key[:])
	if err != nil {
		return false
	}
	want := make([]byte, 16)
	block.Encrypt(want[:8], challenge[:8])
	block.Encrypt(want[8:], challenge[8:])
	return string(want) == string(response)
}

func vncState(t *testing.T, fixture *vncFixture) (*State, *Session) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	_, port, _ := net.SplitHostPort(fixture.listener.Addr().String())
	number, _ := strconv.Atoi(port)
	addStreamHost(state, Host{Label: "Desk", Address: "127.0.0.1", Protocol: protocolVNC, Port: uint16(number)})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	return state, session
}

func connectDesktop(t *testing.T, state *State, session *Session, password string) {
	t.Helper()
	waitUntil(t, state, "the password question", func() bool { return state.modal == modalPassword })
	state.passwordFields[0].Insert(password)
	state.submitPassword()
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width == 200 })
}

func paintDesk(state *State) *gfx.Canvas {
	var canvas gfx.Canvas
	canvas.BeginFrame()
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndFrame()
	return &canvas
}

// keySyms is the keys the fixture was sent, as down or up and the keysym.
func keySyms(messages [][]byte) []string {
	var keys []string
	for _, message := range messages {
		if message[0] != 4 {
			continue
		}
		direction := "up"
		if message[1] == 1 {
			direction = "down"
		}
		keys = append(keys, fmt.Sprintf("%s %x", direction, binary.BigEndian.Uint32(message[4:])))
	}
	return keys
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// VirtualBox uses Right Ctrl to release the keyboard and mouse. Each Ctrl
// key needs its own press and release, even when the desktop loses capture.
func TestVNCControlKeysReleaseIndependently(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	target := hitTerminalList.At(int(session.ID))
	state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyControlRight})
	state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyControlRight, Release: true})
	state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyControlLeft})
	state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyControlRight})
	state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyControlLeft, Release: true})
	state.toggleCapture(session.desk)

	want := []string{"down ffe4", "up ffe4", "down ffe3", "down ffe4", "up ffe3", "up ffe4"}
	waitUntil(t, state, "both Ctrl keys released", func() bool {
		return len(keySyms(fixture.got())) >= len(want)
	})
	if got := keySyms(fixture.got()); !slices.Equal(got, want) {
		t.Fatalf("VNC keys = %v, want %v", got, want)
	}
}

// VNC types pasted text as key events. A modifier already sent to the
// server must be up for the text, then down again until the user lets go.
func TestVNCPasteModifiers(t *testing.T) {
	for _, tc := range []struct {
		name     string
		modifier gfx.Key
		paste    gfx.KeyEvent
		sym      string
	}{
		{"CtrlV", gfx.KeyControlLeft, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl}, "ffe3"},
		{"RightCtrlV", gfx.KeyControlRight, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl}, "ffe4"},
		{"ShiftInsert", gfx.KeyShiftLeft, gfx.KeyEvent{Key: gfx.KeyInsert, Modifiers: gfx.ModifierShift}, "ffe1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := startVNCFixture(t, "secret")
			state, session := vncState(t, fixture)
			connectDesktop(t, state, session, "secret")
			state.options.ClipboardText = func() (string, error) { return "a", nil }
			target := hitTerminalList.At(int(session.ID))
			mod := gfx.KeyEvent{Target: target, Key: tc.modifier, Modifiers: tc.paste.Modifiers}
			state.Key(mod)
			// Paste twice without releasing the modifier. Exercise the raw
			// Ctrl+V route as well as the application's shortcut handler.
			for range 2 {
				key := tc.paste
				key.Target = target
				if tc.modifier == gfx.KeyControlRight || !state.Shortcut(key).Handled {
					state.Key(key)
				}
				key.Release = true
				state.Key(key)
			}
			mod.Release = true
			state.Key(mod)
			state.Key(gfx.KeyEvent{Target: target, Text: "x"})
			state.Key(gfx.KeyEvent{Target: target, Text: "x", Release: true})

			waitUntil(t, state, "the key after paste", func() bool {
				keys := keySyms(fixture.got())
				return len(keys) > 0 && keys[len(keys)-1] == "up 78"
			})
			down, up := "down "+tc.sym, "up "+tc.sym
			want := []string{down, up, "down 61", "up 61", down, up, "down 61", "up 61", down, up, "down 78", "up 78"}
			if got := keySyms(fixture.got()); !slices.Equal(got, want) {
				t.Fatalf("VNC keys = %v, want %v", got, want)
			}
		})
	}
}
