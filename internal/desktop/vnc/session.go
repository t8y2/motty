// Package vnc implements desktop.Session over the RFB protocol of package rfb.
package vnc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"motty/internal/desktop"
	"motty/internal/rfb"
)

// Session is a desktop.Session on a VNC connection.
type Session struct {
	client *rfb.Client
	frame  *desktop.Frame
	opts   desktop.Options
	info   desktop.Info

	done chan struct{}
	mu   sync.Mutex
	err  error
	// remote is the server's clipboard not yet taken, bells the rings not yet
	// counted.
	remote         string
	hasText        bool
	sharing        bool
	bells          int
	closed         bool
	pointerKind    desktop.PointerKind
	pointerShape   desktop.PointerShape
	pointerVersion int
	lastX          int
	lastY          int
	lastButtons    desktop.Buttons
	hasPointer     bool
	// accountUsername and accountPassword are the system account the server
	// authenticated, kept for the login window macOS shows after it (see
	// desktop.AccountSource). Both empty when no account was authenticated.
	accountUsername string
	accountPassword string
	// screens is the layout the server last described (see desktop.ScreenSource):
	// its ExtendedDesktopSize screens, or macOS Screen Sharing's displays when
	// it named them (apple). screensVersion changes whenever the list does.
	screens        []desktop.Screen
	screensVersion uint64
	// apple is whether screens are the displays macOS Screen Sharing named in
	// DisplayInfo2, which it switches itself (SelectScreen asks it); shown is
	// the display it shows alone, zero when it draws every display together.
	apple bool
	shown uint32
	// view is the region of the remote desktop the picture shows, in its
	// pixels; the zero Rect shows all of it. The frame shows the same region,
	// which is set again whenever the desktop is resized. Guarded by mu.
	view desktop.Rect
	// wheelAt and wheelBudget pace wheel notches sent to a macOS Screen
	// Sharing server (see takeWheelNotches). Guarded by mu. wheelClock is
	// time.Now; tests may replace it.
	wheelAt     time.Time
	wheelBudget float32
	wheelClock  func() time.Time
}

var _ desktop.Session = (*Session)(nil)
var _ desktop.FrameRefresher = (*Session)(nil)
var _ desktop.QualityAdjuster = (*Session)(nil)
var _ desktop.PointerSource = (*Session)(nil)
var _ desktop.AccountSource = (*Session)(nil)
var _ desktop.ClipboardSharer = (*Session)(nil)
var _ desktop.CommandPaste = (*Session)(nil)
var _ desktop.WheelScaler = (*Session)(nil)
var _ desktop.ScreenSource = (*Session)(nil)
var _ desktop.ScreenSelector = (*Session)(nil)
var _ desktop.RegionViewer = (*Session)(nil)

// Screens implements desktop.ScreenSource: the screens the server described,
// empty for a server that draws its desktop as one picture and describes none.
// The slice is the session's own and is replaced, never changed, when the list
// changes.
func (session *Session) Screens() ([]desktop.Screen, uint64) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.screens, session.screensVersion
}

// ShownScreen implements desktop.ScreenSelector: the display macOS Screen
// Sharing shows alone, or for a desktop the server draws as one picture the
// screen the view covers.
func (session *Session) ShownScreen() uint32 {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.apple {
		return session.shown
	}
	if session.view.Empty() {
		return 0
	}
	for _, screen := range session.screens {
		if screen.Rect == session.view {
			return screen.ID
		}
	}
	return 0
}

// SelectScreen implements desktop.ScreenSelector: a macOS Screen Sharing
// server is asked to show the display alone, or all of them together for
// zero; a server whose desktop is one picture shows the screen by cropping it.
func (session *Session) SelectScreen(id uint32) error {
	session.mu.Lock()
	apple, shown, screens := session.apple, session.shown, session.screens
	session.mu.Unlock()
	if apple {
		if id == 0 {
			if shown == 0 {
				return nil
			}
			return session.client.SelectDisplay(rfb.AllDisplays)
		}
		found := false
		for _, screen := range screens {
			if screen.ID == id {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("vnc: no display %d", id)
		}
		if shown == id {
			return nil
		}
		return session.client.SelectDisplay(id)
	}
	if id == 0 {
		if session.ViewRegion().Empty() {
			return nil
		}
		return session.SetViewRegion(desktop.Rect{})
	}
	for _, screen := range screens {
		if screen.ID == id {
			if session.ViewRegion() == screen.Rect {
				return nil
			}
			return session.SetViewRegion(screen.Rect)
		}
	}
	return fmt.Errorf("vnc: no screen %d", id)
}

// ViewRegion implements desktop.RegionViewer.
func (session *Session) ViewRegion() desktop.Rect {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.view
}

// SetViewRegion implements desktop.RegionViewer: the session shows rect of the
// remote desktop, asks the server for updates of only that part, and takes
// pointer and wheel positions relative to it.
func (session *Session) SetViewRegion(rect desktop.Rect) error {
	width, height := session.client.Size()
	if rect == (desktop.Rect{X: 0, Y: 0, Width: width, Height: height}) {
		rect = desktop.Rect{}
	}
	if !rect.Empty() && (rect.X < 0 || rect.Y < 0 || rect.Width > width || rect.Height > height ||
		rect.X+rect.Width > width || rect.Y+rect.Height > height) {
		return fmt.Errorf("vnc: a %dx%d region at %d,%d outside the %dx%d desktop", rect.Width, rect.Height, rect.X, rect.Y, width, height)
	}
	session.mu.Lock()
	session.view = rect
	session.mu.Unlock()
	session.frame.SetView(rect)
	if rect.Empty() {
		return session.client.SetRequestRegion(0, 0, 0, 0)
	}
	return session.client.SetRequestRegion(rect.X, rect.Y, rect.Width, rect.Height)
}

// RefreshFrame requests the entire visible region from the VNC server.
func (session *Session) RefreshFrame() error {
	return session.client.RefreshFrame()
}

// framebufferPoint is a point of the picture the session shows (a region of
// the remote desktop) at its place in the remote desktop, which is what the
// server's pointer messages name.
func (session *Session) framebufferPoint(x, y int) (int, int) {
	view := session.frame.View()
	return x + view.X, y + view.Y
}

// SetQuality changes the colour depth and the preferred encoding of the
// running connection.
func (session *Session) SetQuality(colorDepth int, encoding desktop.Encoding) error {
	return session.client.SetQuality(pixelFormat(colorDepth), encodings(encoding))
}

// Open connects to address through dial and starts reading the server. It
// returns rfb.ErrAuthRequired when the server wants a password and opts has none,
// and rfb.ErrAuthFailed when the password was refused: the caller asks the user
// and opens again.
func Open(ctx context.Context, dial desktop.Dialer, address string, opts desktop.Options) (*Session, error) {
	conn, err := dial(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	// The handshake has its own timeout; cancelling the context must end it too.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	config := rfb.Config{
		Username: opts.Username, Password: opts.Password,
		AskPassword: opts.AskPassword, AskCredentials: opts.AskCredentials,
		PixelFormat: pixelFormat(opts.ColorDepth), Encodings: encodings(opts.Encoding),
		Clipboard:        opts.Clipboard,
		AllowUnencrypted: opts.AllowUnencrypted, ServerName: opts.ServerName,
	}
	if opts.VerifyCertificate != nil {
		config.VerifyCertificate = func(der []byte) error {
			return opts.VerifyCertificate(address, der)
		}
	}
	// Keep the system account the server accepts: macOS Screen Sharing shows its
	// own login window after authenticating it, and the workbench types this
	// password there when the user asks (see desktop.AccountSource). Only the
	// account credentials are kept; a password-only server names none.
	var accountUsername, accountPassword string
	if ask := config.AskCredentials; ask != nil {
		config.AskCredentials = func() (string, string, error) {
			username, password, err := ask()
			if err == nil {
				accountUsername, accountPassword = username, password
			}
			return username, password, err
		}
	}
	if opts.VerifyServerKey != nil {
		config.VerifyServerKey = func(publicKeyDER []byte) error {
			return opts.VerifyServerKey(address, publicKeyDER)
		}
	}
	client, err := rfb.Connect(conn, config)
	if !stop() && err == nil {
		err = ctx.Err() // cancelled just as the handshake finished
	}
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, err
	}
	session := &Session{
		client: client, opts: opts, done: make(chan struct{}),
		sharing:     opts.Clipboard,
		pointerKind: desktop.PointerSystem, pointerVersion: 1,
	}
	session.frame = desktop.NewFrame(nil)
	session.accountUsername, session.accountPassword = accountUsername, accountPassword
	session.info = desktop.Info{
		Protocol: "VNC", Name: client.Name, Encrypted: opts.Encrypted || client.Encrypted,
		ProtocolEncrypted: client.Encrypted, Security: client.SecurityMode,
		Authentication: client.Authentication, Cipher: client.Cipher, TLSVersion: client.TLSVersion,
		SecurityTypes: client.SecurityTypes, SecuritySubtypes: client.SecuritySubtypes,
	}
	go session.run(conn)
	return session, nil
}

// pixelFormat is the format a color depth in bits asks the server for; a depth
// VNC has no format for is the full 32 bits.
func pixelFormat(depth int) rfb.PixelFormat {
	switch depth {
	case 16:
		return rfb.Pixel16
	case 8:
		return rfb.Pixel8
	}
	return rfb.Pixel32
}

// encodings is the order of encodings that expresses the user's preference; nil
// leaves it to rfb's default.
func encodings(preferred desktop.Encoding) []int32 {
	switch preferred {
	case desktop.EncodingZRLE:
		return rfb.PreferEncoding(rfb.EncodingZRLE)
	case desktop.EncodingHextile:
		return rfb.PreferEncoding(rfb.EncodingHextile)
	case desktop.EncodingRaw:
		return rfb.PreferEncoding(rfb.EncodingRaw)
	}
	return nil
}

// sink gives rfb the frame to draw on, and takes the bell and the clipboard.
type sink struct {
	*desktop.Frame
	session *Session
}

func (s sink) Resize(width, height int) {
	// The chosen region outlives the picture being made again when the new
	// desktop still holds it; a desktop that no longer does shows all of it.
	s.session.mu.Lock()
	view := s.session.view
	if !view.Empty() && !(desktop.Rect{Width: width, Height: height}.Contains(view)) {
		view = desktop.Rect{}
		s.session.view = view
	}
	s.session.mu.Unlock()
	s.Frame.Resize(width, height)
	s.Frame.SetView(view)
	s.session.wake()
}

// Screens keeps the layout the server described. A list the same as the one
// held changes nothing, so the version stays and nothing is woken.
func (s sink) Screens(screens []rfb.Screen) {
	converted := make([]desktop.Screen, len(screens))
	for index, screen := range screens {
		converted[index] = desktop.Screen{ID: screen.ID, Rect: desktop.Rect{
			X: screen.X, Y: screen.Y, Width: screen.Width, Height: screen.Height,
		}}
	}
	s.session.mu.Lock()
	if s.session.apple {
		// The Mac names its displays itself; a generic screen list says less.
		s.session.mu.Unlock()
		return
	}
	if !slices.Equal(s.session.screens, converted) {
		s.session.screens, s.session.screensVersion = converted, s.session.screensVersion+1
		s.session.mu.Unlock()
		s.session.wake()
		return
	}
	s.session.mu.Unlock()
}

// DisplayInfo keeps the displays macOS Screen Sharing described and the one it
// shows. A list the same as the one held keeps the version, so the workbench
// keeps its choice; a change of the shown display wakes for the menu.
func (s sink) DisplayInfo(info rfb.DisplayInfo) {
	converted := make([]desktop.Screen, len(info.Displays))
	for index, display := range info.Displays {
		converted[index] = desktop.Screen{ID: display.ID, Rect: desktop.Rect{
			X: display.X, Y: display.Y, Width: display.Width, Height: display.Height,
		}}
	}
	shown := info.Shown
	if shown == rfb.AllDisplays {
		shown = 0
	}
	s.session.mu.Lock()
	changed := !s.session.apple || !slices.Equal(s.session.screens, converted)
	shownChanged := !s.session.apple || shown != s.session.shown
	s.session.apple, s.session.shown = true, shown
	if changed {
		s.session.screens, s.session.screensVersion = converted, s.session.screensVersion+1
	}
	s.session.mu.Unlock()
	if changed || shownChanged {
		s.session.wake()
	}
}

func (s sink) Flush() {
	s.session.wake()
}

func (s sink) Bell() {
	s.session.mu.Lock()
	s.session.bells++
	s.session.mu.Unlock()
	s.session.wake()
}

// cursorVisible reports whether a decoded cursor shape has any opaque pixel.
func cursorVisible(bgra []byte) bool {
	for index := 3; index < len(bgra); index += 4 {
		if bgra[index] != 0 {
			return true
		}
	}
	return false
}

func (s sink) Cursor(hotX, hotY, width, height int, bgra []byte) {
	empty := width == 0 || height == 0
	visible := !empty && cursorVisible(bgra)
	s.session.mu.Lock()
	switch {
	case !visible && s.session.opts.ShowLocalPointer:
		// The server shows no pointer of its own that it could paint into the
		// picture, as x0vncserver does on a headless display; keep the local
		// pointer where the user can find it.
		s.session.pointerKind = desktop.PointerSystem
		s.session.pointerShape = desktop.PointerShape{}
	case empty:
		s.session.pointerKind = desktop.PointerHidden
		s.session.pointerShape = desktop.PointerShape{}
	default:
		s.session.pointerKind = desktop.PointerBitmap
		s.session.pointerShape = desktop.PointerShape{
			Width:  width,
			Height: height,
			HotX:   hotX,
			HotY:   hotY,
			BGRA:   bgra,
		}
	}
	s.session.pointerVersion++
	s.session.mu.Unlock()
	s.session.wake()
}

func (s sink) ServerText(text string) {
	s.session.mu.Lock()
	if !s.session.sharing {
		s.session.mu.Unlock()
		return
	}
	s.session.remote, s.session.hasText = text, true
	s.session.mu.Unlock()
	s.session.wake()
}

func (session *Session) wake() {
	if session.opts.Notify != nil {
		session.opts.Notify()
	}
}

func (session *Session) run(conn net.Conn) {
	err := session.client.Run(sink{session.frame, session})
	conn.Close()
	session.mu.Lock()
	if session.closed {
		err = nil
	}
	session.pointerKind = desktop.PointerSystem
	session.pointerShape = desktop.PointerShape{}
	session.pointerVersion++
	session.err = err
	session.accountUsername, session.accountPassword = "", ""
	session.mu.Unlock()
	close(session.done)
	session.wake()
}

// PointerShape implements desktop.PointerSource.
func (session *Session) PointerShape() (desktop.PointerKind, desktop.PointerShape, int) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.pointerKind, session.pointerShape, session.pointerVersion
}

// Account implements desktop.AccountSource: the system account the server
// accepted and the password it was let in with, which macOS still asks for at
// its own login window after the connection is authenticated.
func (session *Session) Account() (username, password string, ok bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.accountUsername, session.accountPassword,
		session.accountUsername != "" && session.accountPassword != ""
}

// appleScreenSharing reports whether the server is macOS Screen Sharing: it
// announced Apple's vendor protocol version, authenticated with Apple Remote
// Desktop, or described its displays in DisplayInfo2.
func (session *Session) appleScreenSharing() bool {
	session.mu.Lock()
	apple := session.apple
	session.mu.Unlock()
	return apple || session.client.Security == 30 || session.client.Apple
}

// CommandPastes implements desktop.CommandPaste: macOS Screen Sharing
// authenticates with Apple Remote Desktop or describes its displays, and its
// desktop pastes with Command+V (Meta+V).
func (session *Session) CommandPastes() bool {
	return session.appleScreenSharing()
}

// WheelPixelsPerNotch implements desktop.WheelScaler: macOS Screen Sharing
// scrolls one point per standard wheel notch, so the workbench sends it a
// notch per logical pixel of the gesture. Other servers keep its default.
func (session *Session) WheelPixelsPerNotch() float32 {
	if session.appleScreenSharing() {
		return 1
	}
	return 0
}

func (session *Session) Info() desktop.Info                 { return session.info }
func (session *Session) Size() (width, height int)          { return session.frame.Size() }
func (session *Session) Present(dst desktop.Presenter) bool { return session.frame.Present(dst) }
func (session *Session) Snapshot(dst []byte) ([]byte, int, int) {
	return session.frame.Snapshot(dst)
}
func (session *Session) Done() <-chan struct{} { return session.done }

func (session *Session) Err() error {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.err
}

func (session *Session) SetActive(active bool) { session.client.SetActive(active) }

func (session *Session) Close() error {
	session.mu.Lock()
	session.closed = true
	session.mu.Unlock()
	return session.client.Close()
}

func (session *Session) RemoteClipboard() (string, bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	text, ok := session.remote, session.hasText
	session.remote, session.hasText = "", false
	return text, ok
}

func (session *Session) Bells() int {
	session.mu.Lock()
	defer session.mu.Unlock()
	bells := session.bells
	session.bells = 0
	return bells
}

func (session *Session) SetClipboard(text string) error {
	if !session.clipboardShared() {
		return nil
	}
	return session.client.SendClipboard(text)
}

// SetClipboardSharing turns the clipboard exchange on or off while the session
// runs. Turning it off drops what the server copied here and stops offering the
// local clipboard. Turning it on requests the server's current text.
func (session *Session) SetClipboardSharing(shared bool) {
	if shared {
		session.mu.Lock()
		session.sharing = true
		session.remote, session.hasText = "", false
		session.mu.Unlock()
		// What the remote copied while the exchange was off is still on its
		// clipboard; ask for it now instead of waiting for the next copy.
		_ = session.client.RequestClipboard()
		return
	}
	session.mu.Lock()
	session.sharing = false
	session.remote, session.hasText = "", false
	session.mu.Unlock()
	// A server that asks for the last text afterwards must find nothing.
	session.client.ClearClipboard()
}

// ShareNextClipboardCopy drops queued text and accepts new copies without
// fetching an older one.
func (session *Session) ShareNextClipboardCopy() {
	session.mu.Lock()
	session.sharing = true
	session.remote, session.hasText = "", false
	session.mu.Unlock()
	_ = session.client.ResumeClipboard()
}

func (session *Session) clipboardShared() bool {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.sharing
}

// RFB pointer button bits: the three buttons, then the wheel as button presses.
const (
	rfbLeft       = 1 << 0
	rfbMiddle     = 1 << 1
	rfbRight      = 1 << 2
	rfbWheelUp    = 1 << 3
	rfbWheelDown  = 1 << 4
	rfbWheelLeft  = 1 << 5
	rfbWheelRight = 1 << 6
)

func rfbButtons(buttons desktop.Buttons) uint8 {
	var mask uint8
	if buttons&desktop.ButtonLeft != 0 {
		mask |= rfbLeft
	}
	if buttons&desktop.ButtonMiddle != 0 {
		mask |= rfbMiddle
	}
	if buttons&desktop.ButtonRight != 0 {
		mask |= rfbRight
	}
	return mask
}

func (session *Session) SendPointer(x, y int, buttons desktop.Buttons) error {
	x, y = session.framebufferPoint(x, y)
	session.mu.Lock()
	if session.hasPointer && session.lastX == x && session.lastY == y && session.lastButtons == buttons {
		session.mu.Unlock()
		return nil
	}
	session.hasPointer = true
	session.lastX, session.lastY, session.lastButtons = x, y, buttons
	session.mu.Unlock()
	return session.client.SendPointer(x, y, rfbButtons(buttons))
}

// maxNotches bounds what one wheel gesture sends to a server that scrolls
// lines per notch.
const maxNotches = 10

// macOS Screen Sharing scrolls one point per wheel notch, so a scroll gesture
// is sent it as a notch per logical pixel. It keeps up with about 2000 notches
// a second; beyond that the backlog keeps the remote scrolling after the
// fingers stop. appleWheelRate paces the notches, and appleWheelBurst is the
// most that may be taken at once (a tenth of a second's worth).
const (
	appleWheelRate  = 2000
	appleWheelBurst = 200
)

func (session *Session) SendWheel(x, y int, wheel desktop.Wheel, buttons desktop.Buttons) error {
	x, y = session.framebufferPoint(x, y)
	base := rfbButtons(buttons)
	apple := session.appleScreenSharing()
	notch := func(count int, negative, positive uint8, limit int) error {
		button := positive
		if count < 0 {
			button, count = negative, -count
		}
		return session.client.SendWheel(x, y, base, button, min(count, limit))
	}
	if !apple {
		if err := notch(wheel.Y, rfbWheelUp, rfbWheelDown, maxNotches); err != nil {
			return err
		}
		return notch(wheel.X, rfbWheelLeft, rfbWheelRight, maxNotches)
	}
	budget := session.takeWheelNotches(max(wheel.Y, -wheel.Y) + max(wheel.X, -wheel.X))
	paced := func(count int) int {
		allowed := min(max(count, -count), budget)
		budget -= allowed
		if count < 0 {
			return -allowed
		}
		return allowed
	}
	if err := notch(paced(wheel.Y), rfbWheelUp, rfbWheelDown, appleWheelBurst); err != nil {
		return err
	}
	return notch(paced(wheel.X), rfbWheelLeft, rfbWheelRight, appleWheelBurst)
}

// takeWheelNotches takes up to want notches from the macOS Screen Sharing
// wheel budget, refilling it at appleWheelRate up to appleWheelBurst. What
// does not fit is dropped: the fingers are held to that pace.
func (session *Session) takeWheelNotches(want int) int {
	if want <= 0 {
		return 0
	}
	now := time.Now()
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.wheelClock != nil {
		now = session.wheelClock()
	}
	if session.wheelAt.IsZero() {
		session.wheelAt = now
		session.wheelBudget = appleWheelBurst
	} else if elapsed := now.Sub(session.wheelAt); elapsed > 0 {
		session.wheelAt = now
		session.wheelBudget = min(float32(appleWheelBurst), session.wheelBudget+float32(elapsed)*appleWheelRate/float32(time.Second))
	}
	allowed := min(want, int(session.wheelBudget))
	session.wheelBudget -= float32(allowed)
	return allowed
}

// SendKey sends a key by keysym. RFB auto-repeat is driven by the client:
// repeated presses are down events, with a single up event when released.
func (session *Session) SendKey(event desktop.KeyEvent) error {
	keysym := keysymFor(event)
	if keysym == 0 {
		return nil
	}
	return session.client.SendKey(keysym, event.Down)
}

// maxTyped bounds a SendText, which types a character at a time. It is the
// text limit of a VNC clipboard, so a pasted clipboard is not cut short.
const maxTyped = rfb.MaxClipboard

// shiftKeysym is the left Shift keysym, sent around a character a US keyboard
// types with Shift (see shiftedRune).
var shiftKeysym = keysymFor(desktop.KeyEvent{Key: desktop.KeyShift})

func (session *Session) SendText(text string) error {
	typed := 0
	carriageReturn := false
	for _, r := range text {
		if carriageReturn {
			carriageReturn = false
			if r == '\n' {
				continue
			}
		}
		if typed++; typed > maxTyped {
			return errors.New("vnc: text too long to type")
		}
		if r == '\r' {
			carriageReturn = true
			r = '\n'
		}
		keysym := uint32(0)
		shift := false
		switch r {
		case '\n':
			keysym = keysymFor(desktop.KeyEvent{Key: desktop.KeyEnter})
		case '\t':
			keysym = keysymFor(desktop.KeyEvent{Key: desktop.KeyTab})
		default:
			keysym = keysymFor(desktop.KeyEvent{Rune: r})
			shift = shiftedRune(r)
		}
		if keysym == 0 {
			continue
		}
		if shift {
			if err := session.client.SendKey(shiftKeysym, true); err != nil {
				return err
			}
		}
		err := session.client.SendKey(keysym, true)
		if err == nil {
			err = session.client.SendKey(keysym, false)
		}
		if shift {
			if upErr := session.client.SendKey(shiftKeysym, false); err == nil {
				err = upErr
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
