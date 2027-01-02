//go:build js && wasm

package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall/js"

	"motty/internal/desktop"
	"motty/internal/desktopremote"
)

// openDesktopSession opens the remote desktop through the relay's /desktop
// service: the relay runs the VNC, RDP or SPICE client and sends framebuffer
// rectangles, while the page only presents them and sends input back.
func openDesktopSession(ctx context.Context, request desktopRequest) (desktop.Session, error) {
	host := request.Host
	protocol := "vnc"
	switch host.Protocol {
	case protocolRDP:
		protocol = "rdp"
	case protocolSPICE:
		protocol = "spice"
	}
	var username, domain string
	if host.Protocol == protocolRDP {
		username, domain = rdpAccount(host.User)
	} else {
		username = request.desktopUsername()
	}
	effects := host.desktopEffects()
	address := host.Address
	var tunnelID string
	if request.Tunnel != nil {
		if !request.TunnelTarget {
			address = "127.0.0.1"
		}
		if provider, ok := request.Tunnel.(interface{ TunnelID() string }); ok {
			tunnelID = provider.TunnelID()
		}
	}
	wire := desktopremote.Request{
		Protocol:              protocol,
		Address:               address,
		Port:                  int(host.Port),
		TunnelID:              tunnelID,
		TunnelRelay:           request.TunnelRelay,
		Timeout:               request.Timeout,
		KeepAlive:             request.KeepAlive,
		Username:              username,
		Domain:                domain,
		ViaSSH:                request.ViaSSH,
		Encrypted:             request.Tunnel != nil,
		Clipboard:             host.Clipboard && !host.desktopReadOnly(),
		ShowLocalPointer:      host.Protocol == protocolVNC && host.ShowLocalPointer,
		ColorDepth:            host.ColorDepth,
		Encoding:              host.PreferredEncoding,
		Width:                 request.Width,
		Height:                request.Height,
		Scale:                 request.Scale,
		Console:               host.Console,
		AlternateShell:        host.AlternateShell,
		StandardSecurity:      host.StandardSecurity,
		AllowStandardSecurity: host.StandardFallback,
		TLSOnly:               host.TLSOnly,
		LegacyTLS:             host.LegacyTLS,
		RawNTLM:               host.RawNTLM,
		NoH264:                host.NoH264,
		SpiceTLS:              host.SpiceTLS,
		Effects:               &effects,
		LockKeys:              request.LockKeys,
		TimeZone:              browserTimeZone(),
	}
	if host.Protocol == protocolVNC {
		wire.VNCAuthOnly = host.VNCAuthOnly
		wire.VNCServerName = host.Address
	}
	base := js.Global().Get("mottyDesktopURL").String()
	token := js.Global().Get("mottyRelayToken").String()
	if token != "" {
		separator := "?"
		if strings.Contains(base, "?") {
			separator = "&"
		}
		base += separator + "token=" + url.QueryEscape(token)
	}
	session := &webDesktopSession{
		request: request,
		sharing: wire.Clipboard,
		notify:  request.Notify,
		done:    make(chan struct{}),
		ready:   make(chan error, 1),
	}
	session.frame = desktop.NewFrame(session.wake)
	session.open(base, wire)
	select {
	case err := <-session.ready:
		if err != nil {
			_ = session.Close()
			return nil, err
		}
		session.mu.Lock()
		canRefresh := session.canRefreshFrame
		session.mu.Unlock()
		if canRefresh {
			return &refreshableWebDesktop{session}, nil
		}
		return session, nil
	case <-ctx.Done():
		_ = session.Close()
		return nil, ctx.Err()
	}
}

type webDesktopSession struct {
	request desktopRequest
	notify  func()
	ws      js.Value

	frame *desktop.Frame

	mu           sync.Mutex
	info         desktop.Info
	clipboard    string
	hasClipboard bool
	sharing      bool
	bells        int
	err          error
	closed       bool

	canRefreshFrame bool

	done      chan struct{}
	doneOnce  sync.Once
	ready     chan error
	readyOnce sync.Once
	sendMu    sync.Mutex
	closeOnce sync.Once

	onOpen    js.Func
	onMessage js.Func
	onClose   js.Func
	onError   js.Func
}

// An older relay does not announce the refresh capability.
type refreshableWebDesktop struct {
	*webDesktopSession
}

func (session *refreshableWebDesktop) RefreshFrame() error {
	return session.send(desktopremote.Message{Op: desktopremote.OpRefreshFrame})
}

func (session *webDesktopSession) wake() {
	if session.notify != nil {
		session.notify()
	}
}

func (session *webDesktopSession) signalReady(err error) {
	session.readyOnce.Do(func() {
		session.ready <- err
	})
}

func (session *webDesktopSession) open(address string, request desktopremote.Request) {
	ws := js.Global().Get("WebSocket").New(address)
	ws.Set("binaryType", "arraybuffer")
	session.ws = ws
	session.onOpen = js.FuncOf(func(js.Value, []js.Value) any {
		session.send(desktopremote.Message{Op: desktopremote.OpOpen, Request: &request})
		return nil
	})
	session.onMessage = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 {
			return nil
		}
		session.receive(args[0].Get("data"))
		return nil
	})
	session.onClose = js.FuncOf(func(js.Value, []js.Value) any {
		session.mu.Lock()
		closed := session.closed
		session.mu.Unlock()
		if !closed {
			session.finish(ioEOF)
		}
		session.signalReady(errors.New("web desktop: connection closed"))
		return nil
	})
	session.onError = js.FuncOf(func(js.Value, []js.Value) any {
		session.signalReady(errors.New("web desktop: connection failed"))
		return nil
	})
	ws.Set("onopen", session.onOpen)
	ws.Set("onmessage", session.onMessage)
	ws.Set("onclose", session.onClose)
	ws.Set("onerror", session.onError)
}

var ioEOF = errors.New("EOF")

func (session *webDesktopSession) receive(data js.Value) {
	if data.Type() == js.TypeString {
		var message desktopremote.Message
		if json.Unmarshal([]byte(data.String()), &message) != nil {
			return
		}
		session.handle(message)
		return
	}
	u8 := js.Global().Get("Uint8Array").New(data)
	buffer := make([]byte, u8.Length())
	js.CopyBytesToGo(buffer, u8)
	header, ok := desktopremote.DecodeFrameHeader(buffer)
	if !ok {
		return
	}
	switch header.Kind {
	case desktopremote.FrameResize:
		session.frame.Resize(header.Width, header.Height)
	case desktopremote.FrameUpdate:
		pix := buffer[header.PixelsOffset:]
		if len(pix) >= header.Width*header.Height*4 {
			session.frame.Update(header.X, header.Y, header.Width, header.Height, pix[:header.Width*header.Height*4], header.Width*4)
		}
	}
}

func (session *webDesktopSession) handle(message desktopremote.Message) {
	switch message.Op {
	case desktopremote.OpReady:
		session.mu.Lock()
		if message.Info != nil {
			session.info = *message.Info
		}
		session.canRefreshFrame = message.CanRefreshFrame
		session.mu.Unlock()
		session.signalReady(nil)
	case desktopremote.OpFailed:
		err := message.OpenError()
		session.signalReady(err)
		session.finish(err)
	case desktopremote.OpAsk:
		if message.Ask == nil {
			return
		}
		go session.answer(message.ID, *message.Ask)
	case desktopremote.OpClipboard:
		session.mu.Lock()
		if !session.sharing {
			session.mu.Unlock()
			return
		}
		session.clipboard, session.hasClipboard = message.Text, true
		session.mu.Unlock()
		session.wake()
	case desktopremote.OpBell:
		session.mu.Lock()
		session.bells += message.Bells
		session.mu.Unlock()
		session.wake()
	case desktopremote.OpEnded:
		var err error
		if message.Error != "" {
			err = errors.New(message.Error)
		}
		session.finish(err)
	}
}

func (session *webDesktopSession) answer(id uint64, ask desktopremote.Ask) {
	answer := desktopremote.Answer{}
	switch ask.Kind {
	case desktopremote.AskPassword:
		if session.request.Ask == nil {
			answer.Error = "no password prompt is available"
		} else if password, err := session.request.Ask(); err != nil {
			answer.Error = err.Error()
		} else {
			answer.Password = password
		}
	case desktopremote.AskCredentials:
		if session.request.AskCredentials == nil {
			answer.Error = "no credential prompt is available"
		} else if username, password, err := session.request.AskCredentials(); err != nil {
			answer.Error = err.Error()
		} else {
			answer.Username, answer.Password = username, password
		}
	case desktopremote.AskCertificate, desktopremote.AskServerKey:
		typedAddress := net.JoinHostPort(session.request.Host.Address, strconv.Itoa(int(session.request.Host.Port)))
		var err error
		if ask.Kind == desktopremote.AskCertificate {
			if session.request.Verify != nil {
				err = session.request.Verify(typedAddress, ask.DER)
			} else {
				err = errors.New("certificate verification is unavailable")
			}
		} else if session.request.VerifyServerKey != nil {
			err = session.request.VerifyServerKey(typedAddress, ask.DER)
		} else {
			err = errors.New("server key verification is unavailable")
		}
		if err != nil {
			answer.Error = err.Error()
		} else {
			answer.Accept = true
		}
	}
	session.send(desktopremote.Message{Op: desktopremote.OpAnswer, ID: id, Answer: &answer})
}

func (session *webDesktopSession) send(message desktopremote.Message) error {
	session.mu.Lock()
	closed := session.closed
	session.mu.Unlock()
	if closed {
		return errors.New("web desktop: session is closed")
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	session.sendMu.Lock()
	defer session.sendMu.Unlock()
	defer func() { _ = recover() }()
	session.ws.Call("send", string(payload))
	return nil
}

func (session *webDesktopSession) finish(err error) {
	session.mu.Lock()
	if !session.closed {
		session.closed = true
		session.err = err
	}
	session.mu.Unlock()
	session.doneOnce.Do(func() { close(session.done) })
}

func (session *webDesktopSession) Info() desktop.Info {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.info
}

func (session *webDesktopSession) Size() (int, int) { return session.frame.Size() }
func (session *webDesktopSession) Present(dst desktop.Presenter) bool {
	return session.frame.Present(dst)
}
func (session *webDesktopSession) Snapshot(dst []byte) ([]byte, int, int) {
	return session.frame.Snapshot(dst)
}
func (session *webDesktopSession) Done() <-chan struct{} { return session.done }
func (session *webDesktopSession) Err() error {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.err
}
func (session *webDesktopSession) SendPointer(x, y int, buttons desktop.Buttons) error {
	return session.send(desktopremote.Message{Op: desktopremote.OpPointer, X: x, Y: y, Buttons: buttons})
}
func (session *webDesktopSession) SendWheel(x, y int, wheel desktop.Wheel, buttons desktop.Buttons) error {
	return session.send(desktopremote.Message{Op: desktopremote.OpWheel, X: x, Y: y, Wheel: wheel, Buttons: buttons})
}
func (session *webDesktopSession) SendKey(event desktop.KeyEvent) error {
	return session.send(desktopremote.Message{Op: desktopremote.OpKey, Key: &event})
}
func (session *webDesktopSession) SendText(text string) error {
	return session.send(desktopremote.Message{Op: desktopremote.OpText, Text: text})
}
func (session *webDesktopSession) SetClipboard(text string) error {
	return session.send(desktopremote.Message{Op: desktopremote.OpSetClipboard, Text: text})
}
func (session *webDesktopSession) RemoteClipboard() (string, bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if !session.hasClipboard {
		return "", false
	}
	text := session.clipboard
	session.clipboard, session.hasClipboard = "", false
	return text, true
}
func (session *webDesktopSession) Bells() int {
	session.mu.Lock()
	defer session.mu.Unlock()
	count := session.bells
	session.bells = 0
	return count
}
func (session *webDesktopSession) SetActive(active bool) {
	_ = session.send(desktopremote.Message{Op: desktopremote.OpActive, Active: active})
}
func (session *webDesktopSession) SetQuality(colorDepth int, encoding desktop.Encoding) error {
	return session.send(desktopremote.Message{Op: desktopremote.OpQuality, ColorDepth: colorDepth, Encoding: encoding})
}
func (session *webDesktopSession) SetClipboardSharing(shared bool) {
	session.setClipboardSharing(shared, false)
}
func (session *webDesktopSession) ShareNextClipboardCopy() {
	session.setClipboardSharing(true, true)
}
func (session *webDesktopSession) setClipboardSharing(shared, keepLocal bool) {
	session.mu.Lock()
	session.sharing = shared
	if !shared || keepLocal {
		session.clipboard, session.hasClipboard = "", false
	}
	session.mu.Unlock()
	_ = session.send(desktopremote.Message{Op: desktopremote.OpShared, Shared: shared, KeepLocal: keepLocal})
}
func (session *webDesktopSession) SyncLockKeys(keys desktop.LockKeys) error {
	return session.send(desktopremote.Message{Op: desktopremote.OpLockKeys, LockKeys: keys})
}
func (session *webDesktopSession) Close() error {
	session.closeOnce.Do(func() {
		if session.ws.Type() != js.TypeUndefined && session.ws.Type() != js.TypeNull {
			defer func() { _ = recover() }()
			session.ws.Call("close")
		}
		session.sendMu.Lock()
		session.sendMu.Unlock()
		session.finish(nil)
	})
	return nil
}

// browserTimeZone is the IANA name of the browser's time zone, or "" when Intl
// does not say.
func browserTimeZone() (name string) {
	defer func() {
		if recover() != nil {
			name = ""
		}
	}()
	zone := js.Global().Get("Intl").Call("DateTimeFormat").Call("resolvedOptions").Get("timeZone")
	if zone.Type() != js.TypeString {
		return ""
	}
	return zone.String()
}
