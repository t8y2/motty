package workbench

import (
	"crypto/des"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"net"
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
	ard bool
	// screens, when set, is the layout the server describes with an
	// ExtendedDesktopSize rectangle before its picture: each screen as x, y,
	// width and height in the 200x100 desktop.
	screens [][4]int
	// requests are the FramebufferUpdateRequests the client sent.
	requests []updateRequest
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
	}
	if !fixture.ard {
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
		default:
			return
		}
	}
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
