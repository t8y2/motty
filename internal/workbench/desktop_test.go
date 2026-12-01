package workbench

import (
	"context"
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
	"time"
	"unicode"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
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
		// The expected answer is computed by the client's own routine through a
		// second handshake-free path: the fixture only checks the password was typed
		// by looking at what the client sent for the known challenge.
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
	drawn := false
	for {
		kind := read(1)
		if kind == nil {
			return
		}
		switch kind[0] {
		case 3: // update request: draw once, then answer later ones with an empty update
			read(9)
			if !drawn {
				drawn = true
				update := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 200, 0, 100, 0, 0, 0, 0}
				for range 200 * 100 {
					update = append(update, 200, 100, 20, 0)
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
	if read(2*128) == nil { // the encrypted account and password, then the public key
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
			continue // pointer messages and key releases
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

func TestOpeningDesktopReusesOnlyMatchingConnectionSettings(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	state.startupReuse = true
	connectDesktop(t, state, session, "secret")
	first, host := session.ID, session.host
	if opened := state.openHostSession(host); opened == nil || opened.ID != first {
		t.Fatal("unchanged desktop did not reuse its session")
	}
	host.Clipboard = !host.Clipboard
	if opened := state.openHostSession(host); opened == nil || opened.ID == first {
		t.Fatal("desktop with changed clipboard policy reused the old session")
	}
}

func paintDesk(state *State) *gfx.Canvas {
	var canvas gfx.Canvas
	canvas.BeginFrame()
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndFrame()
	return &canvas
}

func TestVNCHostAsksForThePasswordThenShowsTheDesktopAndSendsInput(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	canvas := paintDesk(state)
	if len(canvas.Images()) == 0 {
		t.Fatal("the picture was not painted")
	}
	hit := hitTerminalList.At(int(session.ID))
	area := desktopLayout(gfx.Size{Width: 1400, Height: 900}, false).area
	origin, scale := session.desk.place(area)
	if scale <= 1 {
		t.Fatalf("a 200x100 desktop in a 1400x900 pane is shown at %v", scale)
	}

	// A press at the picture's center is the remote's center, with the left button.
	cx, cy := origin.X+100*scale, origin.Y+50*scale
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: cx, Y: cy, Target: hit, ClickCount: 1})
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: cx, Y: cy, Target: hit})
	waitUntil(t, state, "the pointer events", func() bool { return len(fixture.got()) >= 2 })
	down, up := fixture.got()[0], fixture.got()[1]
	x, y := int(binary.BigEndian.Uint16(down[2:])), int(binary.BigEndian.Uint16(down[4:]))
	if down[1] != 1 || abs(x-100) > 1 || abs(y-50) > 1 || up[1] != 0 {
		t.Fatalf("down %v up %v: want the left button at 100,50", down, up)
	}

	// Enter goes down and up as the keyboard does it; typed text, as an input
	// method commits it, is typed by its characters.
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hit})
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hit, Release: true})
	state.desktopText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "é"})
	waitUntil(t, state, "the key events", func() bool { return len(fixture.got()) >= 6 })
	keys := fixture.got()[2:6]
	want := []struct {
		down bool
		sym  uint32
	}{{true, 0xff0d}, {false, 0xff0d}, {true, 0xe9}, {false, 0xe9}}
	for index, expectation := range want {
		if (keys[index][1] == 1) != expectation.down || binary.BigEndian.Uint32(keys[index][4:]) != expectation.sym {
			t.Fatalf("key message %d = %v", index, keys[index])
		}
	}
	state.Scroll(gfx.ScrollEvent{X: cx, Y: cy, DeltaY: 90, Viewport: gfx.Size{Width: 1400, Height: 900}, Target: hit})
	waitUntil(t, state, "the wheel", func() bool { return len(fixture.got()) >= 10 })
	if wheel := fixture.got()[6]; wheel[1] != 1<<4 {
		t.Fatalf("a scroll down sent %v, want the wheel-down button", wheel)
	}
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

func TestHeldKeysStayDownOnTheRemoteUntilTheyComeUp(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	hit := hitTerminalList.At(int(session.ID))
	send := func(event gfx.KeyEvent) {
		event.Target = hit
		state.Key(event)
	}

	// Shift is down on the remote while it is down here, the key types the
	// capital the layout gives it, and a key's repeat is not sent again.
	send(gfx.KeyEvent{Key: gfx.KeyShiftLeft, Modifiers: gfx.ModifierShift})
	send(gfx.KeyEvent{Text: "a", Typed: "A", Modifiers: gfx.ModifierShift})
	send(gfx.KeyEvent{Text: "a", Typed: "A", Modifiers: gfx.ModifierShift, Repeat: true})
	send(gfx.KeyEvent{Text: "a", Modifiers: gfx.ModifierShift, Release: true})
	send(gfx.KeyEvent{Key: gfx.KeyShiftLeft, Release: true})
	// A key held when the keyboard goes to Motty is let go, and its own release
	// afterwards is not sent a second time.
	send(gfx.KeyEvent{Key: gfx.KeyControlLeft, Modifiers: gfx.ModifierControl})
	state.toggleCapture(session.desk)
	send(gfx.KeyEvent{Key: gfx.KeyControlLeft, Release: true})
	want := []string{"down ffe1", "down 41", "up 41", "up ffe1", "down ffe3", "up ffe3"}
	waitUntil(t, state, "the key messages", func() bool { return len(keySyms(fixture.got())) >= len(want) })
	if got := keySyms(fixture.got()); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("remote keys = %v, want %v", got, want)
	}
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func TestWrongPasswordAsksAgainOnANewConnection(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	waitUntil(t, state, "the password question", func() bool { return state.modal == modalPassword })
	state.passwordFields[0].Insert("guess")
	state.submitPassword()
	waitUntil(t, state, "the question again", func() bool { return state.modal == modalPassword && session.attempt == 2 })
	if state.passwordError == "" {
		t.Fatal("the second question does not say the first answer was refused")
	}
	state.passwordFields[0].Insert("secret")
	state.submitPassword()
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width == 200 })
}

func TestKeyboardCaptureStopsMottyShortcutsUntilTheEscapeChordReleasesIt(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	paintDesk(state)
	hit := hitTerminalList.At(int(session.ID))
	// Motty's own new-tab chord, whichever it is on this platform.
	chord := state.shortcuts.chords.Chord(shortcutNewTab)
	newTab := gfx.KeyEvent{Modifiers: chord.Modifiers, Text: string(rune(chord.Char)), Target: hit}

	if result := state.Shortcut(newTab); result.Handled || state.modal != modalNone || state.activeSection != sectionTerminal {
		t.Fatalf("Motty took Cmd+T while the remote desktop had the keyboard: %+v, modal %v", result, state.modal)
	}
	// The chord then goes to the remote as the keys it is: its modifiers, then
	// the letter, all down.
	modifierKeys := []struct {
		modifier gfx.Modifiers
		key      gfx.Key
		keysym   uint32
	}{
		{gfx.ModifierControl, gfx.KeyControlLeft, 0xffe3}, {gfx.ModifierAlt, gfx.KeyAltLeft, 0xffe9},
		{gfx.ModifierShift, gfx.KeyShiftLeft, 0xffe1}, {gfx.ModifierMeta, gfx.KeyMetaLeft, 0xffeb},
	}
	var want []string
	for _, entry := range modifierKeys {
		if chord.Modifiers&entry.modifier != 0 {
			state.Key(gfx.KeyEvent{Key: entry.key, Modifiers: chord.Modifiers, Target: hit})
			want = append(want, fmt.Sprintf("down %x", entry.keysym))
		}
	}
	state.Key(newTab)
	want = append(want, fmt.Sprintf("down %x", unicode.ToLower(rune(chord.Char))))
	waitUntil(t, state, "the remote to get the chord", func() bool { return len(keySyms(fixture.got())) >= len(want) })
	if got := keySyms(fixture.got()); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("remote keys = %v, want %v", got, want)
	}

	escape := gfx.KeyEvent{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Text: "g", Target: hit}
	if result := state.Shortcut(escape); !result.Handled || !session.desk.released {
		t.Fatal("the escape chord did not release the keyboard")
	}
	// Giving the keyboard to Motty lets go of the chord still held there.
	waitUntil(t, state, "the chord to be released", func() bool { return len(keySyms(fixture.got())) >= 2*len(want) })
	before := len(fixture.got())
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hit})
	state.desktopText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "x"})
	time.Sleep(50 * time.Millisecond)
	if len(fixture.got()) > before {
		t.Fatal("keys went to the remote desktop after the keyboard was released")
	}
	if result := state.Shortcut(newTab); !result.Handled {
		t.Fatal("Motty's shortcuts did not come back after the release")
	}
	state.modal = modalNone // the new-tab picker that shortcut opened
	state.Shortcut(escape)
	if session.desk.released {
		t.Fatal("the escape chord did not capture the keyboard again")
	}
}

func TestDesktopEndedReconnectButtonIsSelectableByPointer(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	fixture.mu.Lock()
	for _, conn := range fixture.conns {
		conn.Close()
	}
	fixture.mu.Unlock()
	waitUntil(t, state, "the end", func() bool { return session.desk != nil && session.desk.ended })
	canvas := paintDesk(state)
	buttonID := state.paneIdentity(session, hitDesktopReconnect)
	btnHit, ok := hitByID(canvas, buttonID)
	if !ok {
		t.Fatalf("reconnect button %v not found in hits", buttonID)
	}
	hits := canvas.Hits()
	var cardBlocked bool
	for _, h := range hits {
		if h.Block && h.Bounds.Width >= 160 && h.Bounds.Height >= 100 {
			cardBlocked = true
			break
		}
	}
	if !cardBlocked {
		t.Fatal("expected dialog card to have a blocking hit region")
	}

	terminalHit, ok := hitByID(canvas, hitTerminalList.At(int(session.ID)))
	if !ok {
		t.Fatal("terminal hit not found")
	}
	if terminalHit.Cursor != gfx.PointerCursorDefault {
		t.Fatalf("terminal hit cursor when ended = %v, want PointerCursorDefault", terminalHit.Cursor)
	}

	cx, cy := btnHit.Bounds.X+btnHit.Bounds.Width/2, btnHit.Bounds.Y+btnHit.Bounds.Height/2
	var topHit gfx.Hit
	var found bool
	for i := len(hits) - 1; i >= 0; i-- {
		h := hits[i]
		if cx >= h.Bounds.X && cx <= h.Bounds.X+h.Bounds.Width && cy >= h.Bounds.Y && cy <= h.Bounds.Y+h.Bounds.Height {
			topHit = h
			found = true
			break
		}
	}
	if !found || topHit.ID != buttonID {
		t.Fatalf("top hit at button (%v, %v) is %v (role=%v), want button %v", cx, cy, topHit.ID, topHit.Role, buttonID)
	}
	state.Click(topHit.ID)
	connectDesktop(t, state, session, "secret")
	if fixture.accepted != 2 {
		t.Fatalf("server accepted %d connections, want 2", fixture.accepted)
	}
}

func TestDesktopEndedCardAndMultiLineReason(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	fixture.mu.Lock()
	for _, conn := range fixture.conns {
		conn.Close()
	}
	fixture.mu.Unlock()
	waitUntil(t, state, "the end", func() bool { return session.desk != nil && session.desk.ended })
	session.err = fmt.Errorf("sshconn: disconnected: disconnected by server: MCS Disconnect PDU: An internal server error occurred")
	canvas := paintDesk(state)

	buttonID := state.paneIdentity(session, hitDesktopReconnect)
	if _, ok := hitByID(canvas, buttonID); !ok {
		t.Fatalf("reconnect button %v not found in hits", buttonID)
	}

	var hasBlock bool
	for _, hit := range canvas.Hits() {
		if hit.Block && hit.Bounds.Width >= 160 && hit.Bounds.Height >= 100 {
			hasBlock = true
			break
		}
	}
	if !hasBlock {
		t.Fatal("expected dialog card to have a blocking hit region")
	}
}

func TestDesktopEndedFullscreenAndChromelessOffersReconnect(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	session.desk.fullscreen = true
	fixture.mu.Lock()
	for _, conn := range fixture.conns {
		conn.Close()
	}
	fixture.mu.Unlock()
	waitUntil(t, state, "the end", func() bool { return session.desk != nil && session.desk.ended })
	canvas := paintDesk(state)

	buttonID := state.paneIdentity(session, hitDesktopReconnect)
	if _, ok := hitByID(canvas, buttonID); !ok {
		t.Fatalf("reconnect button %v not found in fullscreen hits", buttonID)
	}

	session.desk.fullscreen = false
	session.desk.chromeless = true
	canvas = paintDesk(state)
	if _, ok := hitByID(canvas, buttonID); !ok {
		t.Fatalf("reconnect button %v not found in chromeless hits", buttonID)
	}
}

func TestDesktopEndedReconnectRemainsClickableInMinimumPane(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	fixture.mu.Lock()
	for _, conn := range fixture.conns {
		conn.Close()
	}
	fixture.mu.Unlock()
	waitUntil(t, state, "the end", func() bool { return session.desk != nil && session.desk.ended })
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	if !state.splitActivePane(layoutcore.Vertical) {
		t.Fatal("could not split the desktop pane")
	}
	driver := paneDriver(t, state, size)
	divider := hitOf(t, driver, hitPaneDividerList.At(0)).Bounds
	x, y := divider.X+divider.Width/2, divider.Y+divider.Height/2
	if err := driver.Press(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(x, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(x, 0, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	buttonID := state.paneIdentity(session, hitDesktopReconnect)
	button := hitOf(t, driver, buttonID).Bounds
	x, y = button.X+button.Width/2, button.Y+button.Height/2
	if hit, ok := driver.HitTest(x, y); !ok || hit != buttonID {
		t.Fatalf("reconnect center hits %v, %v, want %v", hit, ok, buttonID)
	}
	if err := driver.Click(x, y); err != nil {
		t.Fatal(err)
	}
	connectDesktop(t, state, session, "secret")
}

func TestDesktopEndedReasonCanBeScrolled(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	fixture.mu.Lock()
	for _, conn := range fixture.conns {
		conn.Close()
	}
	fixture.mu.Unlock()
	waitUntil(t, state, "the end", func() bool { return session.desk != nil && session.desk.ended })
	session.err = fmt.Errorf("%s ENDREASON", strings.Repeat("long disconnect reason ", 30))
	driver := desktopDriver(t, state)
	button := hitOf(t, driver, state.paneIdentity(session, hitDesktopReconnect)).Bounds
	if err := driver.Scroll(gfx.ScrollEvent{X: button.X + button.Width/2, Y: button.Y - 10, DeltaY: 2000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	for _, label := range driver.Snapshot().Labels {
		if strings.Contains(label.Value, "ENDREASON") && (!label.Clipped || rectInside(label.Bounds, label.Clip)) {
			return
		}
	}
	t.Fatal("the end of the disconnect reason is not visible after scrolling")
}

func TestDesktopEndedReconnectWorksInPictureModes(t *testing.T) {
	for _, mode := range []string{"chromeless", "fullscreen"} {
		t.Run(mode, func(t *testing.T) {
			fixture := startVNCFixture(t, "secret")
			state, session := vncState(t, fixture)
			connectDesktop(t, state, session, "secret")
			session.desk.chromeless = mode == "chromeless"
			session.desk.fullscreen = mode == "fullscreen"
			fixture.mu.Lock()
			for _, conn := range fixture.conns {
				conn.Close()
			}
			fixture.mu.Unlock()
			waitUntil(t, state, "the end", func() bool { return session.desk != nil && session.desk.ended })
			driver := desktopDriver(t, state)
			buttonID := state.paneIdentity(session, hitDesktopReconnect)
			button := hitOf(t, driver, buttonID).Bounds
			x, y := button.X+button.Width/2, button.Y+button.Height/2
			if hit, ok := driver.HitTest(x, y); !ok || hit != buttonID {
				t.Fatalf("reconnect center hits %v, %v, want %v", hit, ok, buttonID)
			}
			if err := driver.Click(x, y); err != nil {
				t.Fatal(err)
			}
			connectDesktop(t, state, session, "secret")
		})
	}
}

func TestLostConnectionKeepsThePictureAndEnterReconnects(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	fixture.mu.Lock()
	for _, conn := range fixture.conns {
		conn.Close()
	}
	fixture.mu.Unlock()
	waitUntil(t, state, "the end", func() bool { return session.desk != nil && session.desk.ended })
	if !state.canReconnect(session) {
		t.Fatal("an ended desktop offers no reconnect")
	}
	paintDesk(state) // the page with the dimmed picture and the reconnect button
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitTerminalList.At(int(session.ID))})
	connectDesktop(t, state, session, "secret")
	if fixture.accepted != 2 {
		t.Fatalf("server accepted %d connections, want 2", fixture.accepted)
	}
}

func TestVNCHostIsSavedWithoutAPasswordAndKeepsItsSwitches(t *testing.T) {
	host := Host{Label: "Desk", Address: "10.0.0.9", Protocol: protocolVNC, Port: 5901, ViaSSH: true, Clipboard: true, User: "ops"}
	host.finish()
	if host.target != "vnc+ssh://ops@10.0.0.9:5901" {
		t.Fatalf("target = %q", host.target)
	}
	var restored Host
	if !restored.applyTransport(host.transport()) || restored.Protocol != protocolVNC || !restored.ViaSSH || !restored.Clipboard {
		t.Fatalf("restored = %+v", restored)
	}
	direct := Host{Address: "10.0.0.9", Protocol: protocolVNC, User: "alice"}
	direct.normalizeEndpoint()
	if direct.Port != 5900 || direct.User != "alice" {
		t.Fatalf("a direct VNC host keeps port %d, user %q", direct.Port, direct.User)
	}
}

func TestTunneledVNCAnswersTheSSHQuestionsThenDialsTheServerThroughTheChannel(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	_, port, _ := net.SplitHostPort(fixture.listener.Addr().String())
	number, _ := strconv.Atoi(port)
	addStreamHost(state, Host{Label: "Via", Address: "gateway.example.com", User: "ops", Protocol: protocolVNC, Port: uint16(number), ViaSSH: true})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if len(world.configs) != 1 || world.configs[0].Host != "gateway.example.com" || world.configs[0].Port != 22 || world.configs[0].User != "ops" {
		t.Fatalf("the SSH connection was configured as %+v", world.configs)
	}
	ssh, config := world.conns[0], world.configs[0]

	// The SSH server's host key question reaches the user first.
	ssh.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseHostKeyPrompt
		status.HostKey = sshconn.HostKeyInfo{Address: "gateway.example.com:22", Type: "ssh-ed25519", Fingerprint: "SHA256:abc"}
	})
	config.Notify()
	waitUntil(t, state, "the host key question", func() bool { return state.modal == modalHostKey })
	state.Click(hitHostKeyTrust)
	if len(ssh.trusted) != 1 {
		t.Fatalf("the answer did not reach the SSH connection: %v", ssh.trusted)
	}

	// Connected over SSH: the VNC port is dialed from the SSH server's loopback.
	ssh.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		return net.Dial("tcp", fixture.listener.Addr().String())
	}
	ssh.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	config.Notify()
	connectDesktop(t, state, session, "secret")
	if calls := ssh.dialCalls; len(calls) != 1 || calls[0].address != "127.0.0.1:"+port {
		t.Fatalf("dialed %+v through the tunnel", calls)
	}
	if session.desk == nil || !session.host.tunneled() {
		t.Fatal("no desktop")
	}
}

func TestDesktopJumpRouteDialsTheDesktopPortFromTheJumpHost(t *testing.T) {
	for _, relay := range []bool{false, true} {
		name := "through a forwarded channel"
		if relay {
			name = "through the jump host's shell"
		}
		t.Run(name, func(t *testing.T) {
			fixture := startVNCFixture(t, "secret")
			world, options := newWorld(t)
			state := newTestState(t, options)
			state.options.Invalidate = func() {}
			state.connectionReconnect = reconnectOff
			_, port, _ := net.SplitHostPort(fixture.listener.Addr().String())
			number, _ := strconv.Atoi(port)
			desk := addStreamHost(state, Host{Label: "Desk", Address: "10.0.0.9", User: "ops", Protocol: protocolVNC, Port: uint16(number)})
			jump := hostByLabel(t, state, "Staging")
			addProxyRoute(t, state, desk.ID, jump.ID)
			if relay {
				state.proxies[0].ViaShell = true
			}
			state.Click(hitHosts)
			state.selectedHostID = desk.ID
			openHost(state)
			if len(world.configs) != 1 {
				t.Fatalf("dials = %d", len(world.configs))
			}
			config := world.configs[0]
			if config.Host != jump.Address || config.Port != jump.Port || config.User != jump.User {
				t.Fatalf("the route dialed %s@%s:%d, want the jump %s@%s:%d", config.User, config.Host, config.Port, jump.User, jump.Address, jump.Port)
			}
			ssh := world.conns[0]
			to := fixture.listener.Addr().String()
			ssh.dial = func(context.Context, string, string) (net.Conn, error) { return net.Dial("tcp", to) }
			ssh.shellDial = func(context.Context, string, string) (net.Conn, error) { return net.Dial("tcp", to) }
			ssh.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			config.Notify()
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			connectDesktop(t, state, session, "secret")
			want := net.JoinHostPort(desk.Address, strconv.Itoa(number))
			if relay {
				if calls := ssh.shellDialCalls; len(calls) != 1 || calls[0].address != want || calls[0].command != defaultRelayCommand {
					t.Fatalf("shell relay calls = %+v, want %q to %s", calls, defaultRelayCommand, want)
				}
				if len(ssh.dialCalls) != 0 {
					t.Fatalf("the desktop also dialed a channel: %+v", ssh.dialCalls)
				}
			} else if calls := ssh.dialCalls; len(calls) != 1 || calls[0].address != want {
				t.Fatalf("dialed %+v through the jump, want %s from it", calls, want)
			}
			if !session.desktopTunnel {
				t.Fatal("the desktop does not report the SSH tunnel that carries it")
			}
		})
	}
}

func TestDesktopPasswordQuestionCanUseTheSavedSecret(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	_, port, _ := net.SplitHostPort(fixture.listener.Addr().String())
	number, _ := strconv.Atoi(port)
	host := Host{Label: "Desk", Address: "127.0.0.1", Protocol: protocolVNC, Port: uint16(number)}
	host = addStreamHost(state, host)
	if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, hostPasswordPart), "secret"); err != nil {
		t.Fatal(err)
	}
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the desktop from the saved password", func() bool {
		return session.desk != nil && session.desk.width == 200
	})
	if state.modal == modalPassword {
		t.Fatal("the saved desktop password was ignored")
	}
}

func TestDesktopPasswordSaveSurvivesTheConnection(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	waitUntil(t, state, "the password question", func() bool { return state.modal == modalPassword })
	state.secrets.save = true
	state.passwordFields[0].Insert("secret")
	state.submitPassword()
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width == 200 })
	name := state.passwordName(session)
	waitUntil(t, state, "the saved password", func() bool {
		_, found, err := state.secrets.vault.Get(name)
		return err == nil && found
	})
	value, found, err := state.secrets.vault.Get(name)
	if err != nil || !found || value != "secret" {
		t.Fatalf("saved value = %q found=%v err=%v", value, found, err)
	}
}

// TestDesktopTextInputDisablesTheHostInputMethod guards the remote desktop's
// keyboard contract: the host's input method is off while the picture is
// focused, so the keys that switch and feed a method are the remote's own —
// its candidate windows appear inside the picture, the way the platform's own
// client behaves — while the whole keyboard keeps arriving as presses and
// releases (KeyReleases) for the remote to interpret.
func TestDesktopTextInputDisablesTheHostInputMethod(t *testing.T) {
	state := newTestState(t, Options{})
	session := &Session{ID: 1, Address: "desk:0"}
	session.term = newTerminal(80, 24)
	session.desk = newDesktopView(newFollowingDesktop(64, 48, false), false)
	state.sessions = append(state.sessions, *session)
	state.activeSessionID = 1
	input := state.desktopTextInput(&state.sessions[0])
	if input == nil {
		t.Fatal("the focused desktop has no text input")
	}
	if !input.DisableIME {
		t.Fatal("the desktop's text input leaves the host's input method on")
	}
	if !input.KeyReleases {
		t.Fatal("the desktop's text input stopped asking for key releases")
	}
}
