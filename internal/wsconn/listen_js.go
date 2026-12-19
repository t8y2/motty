//go:build js && wasm

package wsconn

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"syscall/js"
	"time"
)

// A page cannot bind a TCP port, so a forward's listener lives on the relay
// serving the page. Listen opens the control socket of one such listener, and
// the relay's accepted connections arrive as streams over it. The protocol is
// described in cmd/motty-relay/forward.go.
const (
	forwardOpen      byte = 1
	forwardData      byte = 2
	forwardClose     byte = 3
	forwardHalfClose byte = 4
)

// Listener is a net.Listener whose sockets are accepted by the relay.
type Listener struct {
	ws   js.Value
	addr Addr

	mu        sync.Mutex
	streams   map[uint32]*relayStream
	accepted  chan *relayStream
	closed    bool
	listening bool
	openErr   error
	timer     *time.Timer

	onOpen    js.Func
	onMessage js.Func
	onClose   js.Func
	onError   js.Func
}

// Listen asks the relay at url (a /forward socket) to bind address, and
// returns at once with a listener whose Addr is the address asked for. A page
// must not block its window on a network answer, so the relay's reply arrives
// later: a refused address, or no answer within openTimeout, becomes the
// listener's first Accept error, where the forward's status reads it.
func Listen(url, address string, openTimeout time.Duration) (net.Listener, error) {
	l := &Listener{
		addr:     Addr(address),
		streams:  make(map[uint32]*relayStream),
		accepted: make(chan *relayStream, 64),
	}
	ws := js.Global().Get("WebSocket").New(url)
	ws.Set("binaryType", "arraybuffer")
	l.ws = ws

	var openOnce sync.Once
	l.onOpen = js.FuncOf(func(js.Value, []js.Value) any {
		openOnce.Do(func() { l.request(address) })
		return nil
	})
	l.onMessage = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			l.receive(args[0].Get("data"))
		}
		return nil
	})
	l.onClose = js.FuncOf(func(js.Value, []js.Value) any {
		l.stop(errors.New("wsconn: the relay closed the forwarded listener"))
		return nil
	})
	l.onError = js.FuncOf(func(js.Value, []js.Value) any {
		l.mu.Lock()
		pending := !l.listening && l.openErr == nil
		l.mu.Unlock()
		if pending {
			l.fail(errors.New("wsconn: the relay refused the forwarded listener"))
		}
		return nil
	})
	ws.Set("onopen", l.onOpen)
	ws.Set("onmessage", l.onMessage)
	ws.Set("onclose", l.onClose)
	ws.Set("onerror", l.onError)

	l.timer = time.AfterFunc(openTimeout, func() {
		l.mu.Lock()
		pending := !l.listening && l.openErr == nil
		l.mu.Unlock()
		if pending {
			l.fail(errors.New("wsconn: the relay did not answer the listen request"))
		}
	})
	return l, nil
}

func (l *Listener) request(address string) {
	message, err := json.Marshal(struct {
		Listen string `json:"listen"`
	}{Listen: address})
	if err != nil {
		l.fail(err)
		return
	}
	l.ws.Call("send", string(message))
}

// receive handles one message from the relay: the reply to the listen request,
// or one frame of a stream.
func (l *Listener) receive(data js.Value) {
	if data.Type() == js.TypeString {
		var reply struct {
			Listening string `json:"listening"`
			Error     string `json:"error"`
		}
		if json.Unmarshal([]byte(data.String()), &reply) != nil {
			return
		}
		if reply.Listening == "" {
			message := reply.Error
			if message == "" {
				message = "the relay refused the address"
			}
			l.fail(errors.New("wsconn: " + message))
			return
		}
		l.mu.Lock()
		l.addr, l.listening = Addr(reply.Listening), true
		timer := l.timer
		l.mu.Unlock()
		if timer != nil {
			timer.Stop()
		}
		return
	}
	u8 := js.Global().Get("Uint8Array").New(data)
	frame := make([]byte, u8.Length())
	js.CopyBytesToGo(frame, u8)
	if len(frame) < 5 {
		return
	}
	id := binary.BigEndian.Uint32(frame[1:5])
	payload := frame[5:]
	kind := frame[0]
	var refused bool

	l.mu.Lock()
	stream := l.streams[id]
	switch kind {
	case forwardOpen:
		if stream == nil {
			stream = &relayStream{id: id, listener: l, notify: make(chan struct{}, 1)}
			l.streams[id] = stream
			select {
			case l.accepted <- stream:
			default:
				// Nobody is accepting: refuse the stream instead of leaking it.
				delete(l.streams, id)
				refused = true
			}
		}
	case forwardClose:
		delete(l.streams, id)
	}
	l.mu.Unlock()

	if refused {
		_ = l.sendFrame(forwardClose, id, nil)
		return
	}
	if stream == nil {
		return
	}
	switch kind {
	case forwardData:
		stream.mu.Lock()
		stream.buf = append(stream.buf, payload...)
		stream.mu.Unlock()
		stream.signal()
	case forwardHalfClose:
		stream.mu.Lock()
		stream.eof = true
		stream.mu.Unlock()
		stream.signal()
	case forwardClose:
		stream.mu.Lock()
		stream.eof, stream.closed = true, true
		stream.mu.Unlock()
		stream.signal()
	}
}

// fail ends the listener because the relay refused it or never answered.
func (l *Listener) fail(err error) {
	l.shutdown(err)
	l.ws.Call("close")
}

// stop ends the listener because its control socket closed.
func (l *Listener) stop(err error) {
	l.shutdown(err)
}

// shutdown records why the listener ended and wakes everything waiting on it.
func (l *Listener) shutdown(err error) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	if l.openErr == nil {
		l.openErr = err
	}
	timer := l.timer
	streams := l.streams
	l.streams = map[uint32]*relayStream{}
	l.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	close(l.accepted)
	for _, stream := range streams {
		stream.mu.Lock()
		stream.eof, stream.closed, stream.err = true, true, err
		stream.mu.Unlock()
		stream.signal()
	}
}

// sendFrame writes one frame of a stream.
func (l *Listener) sendFrame(kind byte, id uint32, payload []byte) error {
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return io.ErrClosedPipe
	}
	frame := make([]byte, 5+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:5], id)
	copy(frame[5:], payload)
	u8 := js.Global().Get("Uint8Array").New(len(frame))
	js.CopyBytesToJS(u8, frame)
	l.ws.Call("send", u8)
	return nil
}

// Accept waits for the next connection the relay accepted.
func (l *Listener) Accept() (net.Conn, error) {
	for {
		l.mu.Lock()
		err := l.openErr
		l.mu.Unlock()
		if err != nil {
			// A refused address or a dead control socket is the listener's own
			// error: the forward reports it in place of a listening status.
			return nil, err
		}
		stream, ok := <-l.accepted
		if !ok {
			return nil, net.ErrClosed
		}
		l.mu.Lock()
		closed := l.closed
		l.mu.Unlock()
		if closed {
			_ = stream.Close()
			continue
		}
		return stream, nil
	}
}

// Close stops the listener on the relay and every stream it accepted.
func (l *Listener) Close() error {
	l.mu.Lock()
	already := l.closed
	l.mu.Unlock()
	if already {
		return nil
	}
	l.ws.Call("close")
	l.shutdown(net.ErrClosed)
	return nil
}

func (l *Listener) Addr() net.Addr {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.addr
}

// relayStream is one accepted connection, carried inside the listener's
// control socket.
type relayStream struct {
	id       uint32
	listener *Listener
	notify   chan struct{}

	mu            sync.Mutex
	buf           []byte
	eof           bool
	closed        bool
	writeClosed   bool
	err           error
	readDeadline  time.Time
	writeDeadline time.Time
}

func (s *relayStream) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *relayStream) Read(p []byte) (int, error) {
	for {
		s.mu.Lock()
		if len(s.buf) > 0 {
			n := copy(p, s.buf)
			s.buf = s.buf[n:]
			s.mu.Unlock()
			return n, nil
		}
		if s.eof {
			err := s.err
			if err == nil {
				err = io.EOF
			}
			s.mu.Unlock()
			return 0, err
		}
		deadline := s.readDeadline
		s.mu.Unlock()

		var timer *time.Timer
		var timeout <-chan time.Time
		if !deadline.IsZero() {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return 0, timeoutError{}
			}
			timer = time.NewTimer(remaining)
			timeout = timer.C
		}
		select {
		case <-s.notify:
			if timer != nil {
				timer.Stop()
			}
		case <-timeout:
			return 0, timeoutError{}
		}
	}
}

func (s *relayStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	closed, writeClosed, deadline := s.closed, s.writeClosed, s.writeDeadline
	s.mu.Unlock()
	if closed || writeClosed {
		return 0, io.ErrClosedPipe
	}
	if !deadline.IsZero() && time.Now().After(deadline) {
		return 0, timeoutError{}
	}
	if err := s.listener.sendFrame(forwardData, s.id, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// CloseWrite reports the end of this side's bytes, so the peer sees EOF while
// the other direction may still carry data.
func (s *relayStream) CloseWrite() error {
	s.mu.Lock()
	if s.closed || s.writeClosed {
		s.mu.Unlock()
		return nil
	}
	s.writeClosed = true
	s.mu.Unlock()
	return s.listener.sendFrame(forwardHalfClose, s.id, nil)
}

func (s *relayStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	return s.listener.sendFrame(forwardClose, s.id, nil)
}

func (s *relayStream) LocalAddr() net.Addr {
	return s.listener.addr
}

func (s *relayStream) RemoteAddr() net.Addr {
	return s.listener.addr
}

func (s *relayStream) SetDeadline(t time.Time) error {
	_ = s.SetReadDeadline(t)
	return s.SetWriteDeadline(t)
}

func (s *relayStream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *relayStream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	return nil
}
