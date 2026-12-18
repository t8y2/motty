// Package spice implements desktop.Session over the SPICE protocol.
package spice

import (
	"context"
	"fmt"
	"sync"

	"motty/internal/desktop"
	spicecore "motty/internal/spice"
)

// ErrAuthFailed is returned when the server refused the ticket password.
var ErrAuthFailed = spicecore.ErrAuthFailed

// ErrNeedTLS is returned when a plaintext SPICE port refuses the connection
// and requires the server's TLS port.
var ErrNeedTLS = spicecore.ErrNeedTLS

// ErrSASLUnsupported is returned when the server offers only SASL
// authentication, which Motty does not support.
var ErrSASLUnsupported = spicecore.ErrSASLUnsupported

// Session is a desktop.Session on a SPICE connection.
type Session struct {
	client *spicecore.Client
	opts   desktop.Options

	mu      sync.Mutex
	sharing bool
	shift   bool
	buttons desktop.Buttons
	lastX   int
	lastY   int
}

var _ desktop.Session = (*Session)(nil)
var _ desktop.ClipboardSharer = (*Session)(nil)
var _ desktop.Resizer = (*Session)(nil)
var _ desktop.PointerSource = (*Session)(nil)

// Open connects to a SPICE server through dial and starts all channels it
// needs. When opts.TLS is set the server's address is its TLS port and the
// handshake runs before any SPICE bytes. It returns ErrAuthFailed when the
// ticket was refused and ErrNeedTLS when a plaintext port requires TLS.
func Open(ctx context.Context, dial desktop.Dialer, address string, opts desktop.Options) (*Session, error) {
	coreOpts := spicecore.Options{
		Address:     address,
		Dialer:      dial,
		TLS:         opts.TLS,
		Password:    opts.Password,
		AskPassword: opts.AskPassword,
		Notify:      opts.Notify,
		Clipboard:   opts.Clipboard,
	}
	if opts.VerifyCertificate != nil {
		coreOpts.VerifyCertificate = func(addr string, der []byte) error {
			return opts.VerifyCertificate(address, der)
		}
	}
	client, err := spicecore.Open(ctx, coreOpts)
	if err != nil {
		return nil, err
	}
	return &Session{
		client:  client,
		opts:    opts,
		sharing: opts.Clipboard,
	}, nil
}

func (s *Session) Info() desktop.Info {
	return desktop.Info{
		Protocol:  "SPICE",
		Name:      s.client.Name(),
		Encrypted: s.opts.Encrypted || s.opts.TLS,
	}
}

func (s *Session) Size() (int, int) { return s.client.Size() }

func (s *Session) Present(dst desktop.Presenter) bool { return s.client.Present(dst) }

func (s *Session) Snapshot(dst []byte) ([]byte, int, int) { return s.client.Snapshot(dst) }

func (s *Session) Done() <-chan struct{} { return s.client.Done() }

func (s *Session) Err() error { return s.client.Err() }

func (s *Session) Close() error { return s.client.Close() }

func (s *Session) Bells() int { return 0 }

func (s *Session) SetActive(active bool) { s.client.SetActive(active) }

func (s *Session) SetClipboardSharing(shared bool) {
	s.mu.Lock()
	s.sharing = shared
	s.mu.Unlock()
	s.client.SetClipboardSharing(shared)
}

func (s *Session) clipboardShared() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sharing
}

func (s *Session) SetClipboard(text string) error {
	if !s.clipboardShared() {
		return nil
	}
	return s.client.SetClipboardText(text)
}

func (s *Session) RemoteClipboard() (string, bool) {
	if !s.clipboardShared() {
		return "", false
	}
	return s.client.TakeRemoteClipboard()
}

func (s *Session) CanResize() bool { return s.client.CanResize() }

func (s *Session) Resize(width, height int, _ float32) error {
	return s.client.Resize(width, height)
}

func (s *Session) PointerShape() (desktop.PointerKind, desktop.PointerShape, int) {
	kind, shape, version := s.client.PointerShape()
	out := desktop.PointerShape{
		Width: shape.Width, Height: shape.Height,
		HotX: shape.HotX, HotY: shape.HotY,
		BGRA: shape.BGRA, Invert: shape.Invert,
	}
	switch kind {
	case spicecore.PointerNone:
		return desktop.PointerNone, out, version
	case spicecore.PointerHidden:
		return desktop.PointerHidden, out, version
	case spicecore.PointerSystem:
		return desktop.PointerSystem, out, version
	case spicecore.PointerBitmap:
		return desktop.PointerBitmap, out, version
	}
	return desktop.PointerNone, out, version
}

func buttonMask(buttons desktop.Buttons) uint8 {
	var mask uint8
	if buttons&desktop.ButtonLeft != 0 {
		mask |= spicecore.ButtonMaskLeft
	}
	if buttons&desktop.ButtonMiddle != 0 {
		mask |= spicecore.ButtonMaskMiddle
	}
	if buttons&desktop.ButtonRight != 0 {
		mask |= spicecore.ButtonMaskRight
	}
	if buttons&desktop.ButtonBack != 0 {
		mask |= spicecore.ButtonMaskSide
	}
	if buttons&desktop.ButtonForward != 0 {
		mask |= spicecore.ButtonMaskExtra
	}
	return mask
}

var buttonEntries = [...]struct {
	bit    desktop.Buttons
	mask   uint8
	button uint8
}{
	{desktop.ButtonLeft, spicecore.ButtonMaskLeft, spicecore.ButtonLeft},
	{desktop.ButtonMiddle, spicecore.ButtonMaskMiddle, spicecore.ButtonMiddle},
	{desktop.ButtonRight, spicecore.ButtonMaskRight, spicecore.ButtonRight},
	{desktop.ButtonBack, spicecore.ButtonMaskSide, spicecore.ButtonSide},
	{desktop.ButtonForward, spicecore.ButtonMaskExtra, spicecore.ButtonExtra},
}

func clampCoord(v int) int {
	if v < 0 {
		return 0
	}
	if v > 16383 {
		return 16383
	}
	return v
}

func (s *Session) sendPosition(x, y int, mask uint8) error {
	if s.client.MouseMode() == spicecore.MouseModeClient {
		return s.client.MousePosition(x, y, mask, 0)
	}
	dx, dy := x-s.lastX, y-s.lastY
	if dx == 0 && dy == 0 {
		return nil
	}
	return s.client.MouseMotion(dx, dy, mask)
}

func (s *Session) SendPointer(x, y int, buttons desktop.Buttons) error {
	x, y = clampCoord(x), clampCoord(y)
	s.mu.Lock()
	defer s.mu.Unlock()
	oldMask := buttonMask(s.buttons)
	moved := x != s.lastX || y != s.lastY
	if moved {
		if err := s.sendPosition(x, y, oldMask); err != nil {
			return err
		}
		s.lastX, s.lastY = x, y
	}
	changed := s.buttons ^ buttons
	if changed == 0 {
		return nil
	}
	mask := oldMask
	for _, entry := range buttonEntries {
		if changed&entry.bit == 0 {
			continue
		}
		var err error
		if buttons&entry.bit != 0 {
			mask |= entry.mask
			err = s.client.MousePress(entry.button, mask)
		} else {
			mask &^= entry.mask
			err = s.client.MouseRelease(entry.button, mask)
		}
		if err != nil {
			s.buttons = buttons
			return err
		}
	}
	s.buttons = buttons
	return nil
}

// maxTyped bounds SendText, which types one scancode pair per character.
const maxTyped = 16 << 10

func (s *Session) SendWheel(x, y int, wheel desktop.Wheel, buttons desktop.Buttons) error {
	_ = buttons
	x, y = clampCoord(x), clampCoord(y)
	s.mu.Lock()
	defer s.mu.Unlock()
	mask := buttonMask(s.buttons)
	if x != s.lastX || y != s.lastY {
		if err := s.sendPosition(x, y, mask); err != nil {
			return err
		}
		s.lastX, s.lastY = x, y
	}
	notches := wheel.Y
	if notches > 10 {
		notches = 10
	} else if notches < -10 {
		notches = -10
	}
	var button, bit uint8
	if notches < 0 {
		button, bit = spicecore.ButtonUp, spicecore.ButtonMaskUp
		notches = -notches
	} else {
		button, bit = spicecore.ButtonDown, spicecore.ButtonMaskDown
	}
	for i := 0; i < notches; i++ {
		if err := s.client.MousePress(button, mask|bit); err != nil {
			return err
		}
		if err := s.client.MouseRelease(button, mask); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) SendKey(event desktop.KeyEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if event.Rune == 0 {
		if event.Key == desktop.KeyShift {
			s.shift = event.Down
		}
		code := keyCode(event.Key)
		if code == 0 {
			return nil
		}
		if event.Down {
			return s.client.KeyDown(code)
		}
		return s.client.KeyUp(code)
	}
	sc, ok := runeCode(event.Rune)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnsupportedCharacter, event.Rune)
	}
	addShift := sc.shift && !s.shift
	if addShift && event.Down {
		if err := s.client.KeyDown(namedKeys[desktop.KeyShift]); err != nil {
			return err
		}
	}
	var err error
	if event.Down {
		err = s.client.KeyDown(sc.code)
	} else {
		err = s.client.KeyUp(sc.code)
	}
	if addShift && !event.Down {
		if uerr := s.client.KeyUp(namedKeys[desktop.KeyShift]); err == nil {
			err = uerr
		}
	}
	return err
}

type textAction struct {
	code  uint32
	shift bool
}

func (s *Session) SendText(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	runes := []rune(text)
	actions := make([]textAction, 0, min(len(runes), maxTyped))
	for i, r := range runes {
		if r == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
			continue
		}
		if len(actions) >= maxTyped {
			return fmt.Errorf("spice: text too long to type")
		}
		sc, ok := runeCode(r)
		if !ok {
			return fmt.Errorf("%w: %q", ErrUnsupportedCharacter, r)
		}
		actions = append(actions, textAction{code: sc.code, shift: sc.shift})
	}
	for _, action := range actions {
		if action.shift {
			if err := s.client.KeyDown(namedKeys[desktop.KeyShift]); err != nil {
				return err
			}
		}
		if err := s.client.KeyDown(action.code); err != nil {
			return err
		}
		if err := s.client.KeyUp(action.code); err != nil {
			return err
		}
		if action.shift {
			if err := s.client.KeyUp(namedKeys[desktop.KeyShift]); err != nil {
				return err
			}
		}
	}
	return nil
}
