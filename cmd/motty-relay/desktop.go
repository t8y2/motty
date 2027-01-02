package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	// The browser's zone is loaded by name, and the relay's image has no
	// zoneinfo of its own.
	_ "time/tzdata"

	"github.com/gorilla/websocket"

	"motty/internal/desktop"
	"motty/internal/desktop/rdp"
	"motty/internal/desktop/spice"
	"motty/internal/desktop/vnc"
	"motty/internal/desktopremote"
	"motty/internal/sshconn"
	"motty/internal/websession"
)

// desktopService serves one remote-desktop connection per WebSocket. The relay
// runs the protocol client (VNC, RDP or SPICE), sends framebuffer rectangles to
// the page and forwards the page's input back; the browser only paints and
// asks its desktop dialogs.
type desktopService struct {
	Upgrader *websocket.Upgrader
	// Tunnels supplies the authenticated SSH connections of live /session
	// sockets, so a desktop reached through an SSH gateway can dial through it.
	Tunnels *websession.Service
	// Open opens a desktop session on the relay. Nil uses the real VNC/RDP/SPICE
	// backends; tests replace it with a fake session.
	Open func(context.Context, desktopremote.Request, desktopremote.AskFuncs, func()) (desktop.Session, error)
}

func (service *desktopService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	upgrader := service.Upgrader
	if upgrader == nil {
		upgrader = &websocket.Upgrader{}
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	open := service.Open
	if open == nil {
		tunnels := service.Tunnels
		open = func(ctx context.Context, request desktopremote.Request, ask desktopremote.AskFuncs, notify func()) (desktop.Session, error) {
			return openRelayDesktop(ctx, request, ask, notify, tunnels)
		}
	}
	serveDesktop(conn, open)
}

func relayDesktopOptions(request desktopremote.Request, ask desktopremote.AskFuncs, notify func()) desktop.Options {
	options := desktop.Options{
		AskPassword: ask.AskPassword, AskCredentials: ask.AskCredentials,
		Notify: notify, Encrypted: request.Encrypted, Clipboard: request.Clipboard,
		ShowLocalPointer: request.ShowLocalPointer,
		ColorDepth:       request.ColorDepth, Encoding: request.Encoding,
		Username: request.Username, Domain: request.Domain,
		Width: request.Width, Height: request.Height, Scale: request.Scale,
		Console: request.Console, AlternateShell: request.AlternateShell,
		StandardSecurity:      request.StandardSecurity,
		AllowStandardSecurity: request.AllowStandardSecurity, TLSOnly: request.TLSOnly,
		LegacyTLS: request.LegacyTLS, RawNTLM: request.RawNTLM, NoH264: request.NoH264,
		TLS: request.SpiceTLS, LockKeys: request.LockKeys,
	}
	if request.Protocol == "rdp" {
		options.TimeZone = relayTimeZone(request.TimeZone)
		effects := desktop.DefaultEffects()
		if request.Effects != nil {
			effects = *request.Effects
		}
		options.Effects = &effects
	}
	if ask.VerifyCertificate != nil {
		options.VerifyCertificate = ask.VerifyCertificate
	}
	if ask.VerifyServerKey != nil {
		options.VerifyServerKey = ask.VerifyServerKey
	}
	return options
}

func openRelayDesktop(ctx context.Context, request desktopremote.Request, ask desktopremote.AskFuncs, notify func(), tunnels *websession.Service) (desktop.Session, error) {
	options := relayDesktopOptions(request, ask, notify)
	timeout := request.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if request.TunnelID != "" {
			if tunnels == nil {
				return nil, errors.New("relay: desktop tunnel is not available")
			}
			return tunnels.DialTunnel(ctx, request.TunnelID, request.TunnelRelay, network, address)
		}
		dialer := net.Dialer{Timeout: timeout, KeepAlive: -1}
		socket, err := dialer.DialContext(ctx, network, address)
		if err == nil && request.KeepAlive > 0 {
			count := 3
			sshconn.ConfigureTCPKeepAlive(socket, sshconn.KeepAliveConfig{
				Interval: request.KeepAlive,
				Timeout:  min(request.KeepAlive, 5*time.Second),
				CountMax: &count,
			})
		}
		return socket, err
	}
	address := net.JoinHostPort(request.Address, strconv.Itoa(request.Port))
	switch request.Protocol {
	case "rdp":
		return rdp.Open(ctx, dial, address, options)
	case "spice":
		return spice.Open(ctx, dial, address, options)
	default:
		options.AllowUnencrypted = request.VNCAuthOnly
		options.ServerName = request.VNCServerName
		return vnc.Open(ctx, dial, address, options)
	}
}

type desktopConnState struct {
	conn    *websocket.Conn
	writeMu sync.Mutex

	open       func(context.Context, desktopremote.Request, desktopremote.AskFuncs, func()) (desktop.Session, error)
	ctx        context.Context
	cancel     context.CancelFunc
	openCancel context.CancelFunc

	mu      sync.Mutex
	session desktop.Session
	closed  bool

	nextAsk atomic.Uint64
	askMu   sync.Mutex
	waiting map[uint64]chan desktopremote.Answer

	notify chan struct{}
}

func serveDesktop(conn *websocket.Conn, open func(context.Context, desktopremote.Request, desktopremote.AskFuncs, func()) (desktop.Session, error)) {
	ctx, cancel := context.WithCancel(context.Background())
	state := &desktopConnState{
		conn: conn, open: open, ctx: ctx, cancel: cancel,
		waiting: map[uint64]chan desktopremote.Answer{},
		notify:  make(chan struct{}, 1),
	}
	defer func() {
		cancel()
		state.mu.Lock()
		if state.openCancel != nil {
			state.openCancel()
		}
		session := state.session
		state.closed = true
		state.mu.Unlock()
		if session != nil {
			_ = session.Close()
		}
	}()
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.TextMessage {
			continue
		}
		var message desktopremote.Message
		if json.Unmarshal(data, &message) != nil {
			continue
		}
		state.handle(message)
	}
}

func (state *desktopConnState) send(message desktopremote.Message) {
	payload, err := json.Marshal(message)
	if err != nil {
		return
	}
	state.writeMu.Lock()
	_ = state.conn.WriteMessage(websocket.TextMessage, payload)
	state.writeMu.Unlock()
}

func (state *desktopConnState) sendFrame(frame []byte) {
	state.writeMu.Lock()
	_ = state.conn.WriteMessage(websocket.BinaryMessage, frame)
	state.writeMu.Unlock()
}

func (state *desktopConnState) wake() {
	select {
	case state.notify <- struct{}{}:
	default:
	}
}

func (state *desktopConnState) ask(ctx context.Context, kind, address string, der []byte) (desktopremote.Answer, error) {
	id := state.nextAsk.Add(1)
	reply := make(chan desktopremote.Answer, 1)
	state.askMu.Lock()
	state.waiting[id] = reply
	state.askMu.Unlock()
	state.send(desktopremote.Message{Op: desktopremote.OpAsk, ID: id, Ask: &desktopremote.Ask{Kind: kind, Address: address, DER: der}})
	select {
	case answer := <-reply:
		if answer.Error != "" {
			return answer, errors.New(answer.Error)
		}
		return answer, nil
	case <-ctx.Done():
		return desktopremote.Answer{}, ctx.Err()
	}
}

func (state *desktopConnState) answer(id uint64, answer desktopremote.Answer) {
	state.askMu.Lock()
	reply := state.waiting[id]
	delete(state.waiting, id)
	state.askMu.Unlock()
	if reply != nil {
		reply <- answer
	}
}

func (state *desktopConnState) handle(message desktopremote.Message) {
	switch message.Op {
	case desktopremote.OpOpen:
		if message.Request == nil {
			return
		}
		state.startOpen(*message.Request)
	case desktopremote.OpAnswer:
		if message.Answer != nil {
			state.answer(message.ID, *message.Answer)
		}
	case desktopremote.OpClose:
		state.cancel()
		state.mu.Lock()
		session := state.session
		state.mu.Unlock()
		if session != nil {
			_ = session.Close()
		}
		_ = state.conn.Close()
	default:
		state.mu.Lock()
		session := state.session
		state.mu.Unlock()
		if session == nil {
			return
		}
		state.handleInput(session, message)
	}
}

func (state *desktopConnState) startOpen(request desktopremote.Request) {
	openCtx, cancel := context.WithCancel(state.ctx)
	state.mu.Lock()
	if state.session != nil || state.closed || state.openCancel != nil {
		state.mu.Unlock()
		cancel()
		return
	}
	state.openCancel = cancel
	state.mu.Unlock()
	ask := desktopremote.AskFuncs{
		AskPassword: func() (string, error) {
			answer, err := state.ask(openCtx, desktopremote.AskPassword, "", nil)
			return answer.Password, err
		},
		AskCredentials: func() (string, string, error) {
			answer, err := state.ask(openCtx, desktopremote.AskCredentials, "", nil)
			return answer.Username, answer.Password, err
		},
		VerifyCertificate: func(address string, der []byte) error {
			answer, err := state.ask(openCtx, desktopremote.AskCertificate, address, der)
			if err != nil {
				return err
			}
			if !answer.Accept {
				return sshconn.ErrHostKeyRejected
			}
			return nil
		},
		VerifyServerKey: func(address string, der []byte) error {
			answer, err := state.ask(openCtx, desktopremote.AskServerKey, address, der)
			if err != nil {
				return err
			}
			if !answer.Accept {
				return sshconn.ErrHostKeyRejected
			}
			return nil
		},
	}
	go func() {
		session, err := state.open(openCtx, request, ask, state.wake)
		if err != nil {
			if openCtx.Err() == nil {
				state.send(desktopremote.OpenFailure(err))
			}
			_ = state.conn.Close()
			return
		}
		state.mu.Lock()
		if state.closed || openCtx.Err() != nil {
			state.mu.Unlock()
			_ = session.Close()
			return
		}
		state.session = session
		state.mu.Unlock()
		info := session.Info()
		_, canRefresh := session.(desktop.FrameRefresher)
		state.send(desktopremote.Message{Op: desktopremote.OpReady, Info: &info, CanRefreshFrame: canRefresh})
		go state.present(openCtx, session, request)
	}()
}

type desktopPresenter struct {
	state *desktopConnState
}

func (p desktopPresenter) Resize(width, height int) {
	p.state.sendFrame(desktopremote.ResizeFrame(width, height))
}

func (p desktopPresenter) Update(x, y, width, height int, pix []byte, stride int) {
	// Present gives a tight stride for the frame; copy defensively in case a
	// backend hands over a wider row.
	if stride == width*4 {
		p.state.sendFrame(desktopremote.UpdateFrame(x, y, width, height, pix[:width*height*4]))
		return
	}
	tight := make([]byte, width*height*4)
	for row := 0; row < height; row++ {
		copy(tight[row*width*4:(row+1)*width*4], pix[row*stride:row*stride+width*4])
	}
	p.state.sendFrame(desktopremote.UpdateFrame(x, y, width, height, tight))
}

func (state *desktopConnState) present(ctx context.Context, session desktop.Session, request desktopremote.Request) {
	presenter := desktopPresenter{state: state}
	flush := func() {
		session.Present(presenter)
		if text, ok := session.RemoteClipboard(); ok {
			state.send(desktopremote.Message{Op: desktopremote.OpClipboard, Text: text})
		}
		if bells := session.Bells(); bells > 0 {
			state.send(desktopremote.Message{Op: desktopremote.OpBell, Bells: bells})
		}
	}
	flush()
	for {
		select {
		case <-state.notify:
			flush()
		case <-session.Done():
			flush()
			reason := ""
			if err := session.Err(); err != nil {
				reason = err.Error()
			}
			state.send(desktopremote.Message{Op: desktopremote.OpEnded, Error: reason})
			return
		case <-ctx.Done():
			return
		}
	}
}

func (state *desktopConnState) handleInput(session desktop.Session, message desktopremote.Message) {
	var err error
	switch message.Op {
	case desktopremote.OpPointer:
		err = session.SendPointer(message.X, message.Y, message.Buttons)
	case desktopremote.OpWheel:
		err = session.SendWheel(message.X, message.Y, message.Wheel, message.Buttons)
	case desktopremote.OpKey:
		if message.Key != nil {
			err = session.SendKey(*message.Key)
		}
	case desktopremote.OpText:
		err = session.SendText(message.Text)
	case desktopremote.OpSetClipboard:
		err = session.SetClipboard(message.Text)
	case desktopremote.OpActive:
		session.SetActive(message.Active)
	case desktopremote.OpRefreshFrame:
		if refresher, ok := session.(desktop.FrameRefresher); ok {
			err = refresher.RefreshFrame()
		}
	case desktopremote.OpQuality:
		if adjuster, ok := session.(desktop.QualityAdjuster); ok {
			err = adjuster.SetQuality(message.ColorDepth, message.Encoding)
		}
	case desktopremote.OpLockKeys:
		if synchronizer, ok := session.(desktop.LockKeySynchronizer); ok {
			err = synchronizer.SyncLockKeys(message.LockKeys)
		}
	case desktopremote.OpShared:
		desktop.SetClipboardSharing(session, message.Shared, message.KeepLocal)
	}
	if err != nil {
		state.send(desktopremote.Message{Op: "error", Error: err.Error()})
	}
}

// relayTimeZone is the zone an RDP session reports: the browser's, not the
// relay's. When the browser did not say, or named a zone the relay does not
// know, it is UTC, as it was before the client reported a zone at all.
func relayTimeZone(name string) func() *time.Location {
	location := time.UTC
	if name != "" {
		if loaded, err := time.LoadLocation(name); err == nil {
			location = loaded
		}
	}
	return func() *time.Location { return location }
}
