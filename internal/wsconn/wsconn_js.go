//go:build js && wasm

// Package wsconn makes the browser's WebSocket usable as a net.Conn, so code
// that opens a TCP stream — the SSH client among it — can run in a page. The
// relay on the other end turns each binary frame into bytes of one TCP stream.
package wsconn

import (
	"errors"
	"io"
	"net"
	"sync"
	"syscall/js"
	"time"
)

// Addr names one end of a WebSocket stream.
type Addr string

func (a Addr) Network() string { return "websocket" }
func (a Addr) String() string  { return string(a) }

type timeoutError struct{}

func (timeoutError) Error() string   { return "wsconn: i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// Conn is one WebSocket carrying a byte stream.
type Conn struct {
	ws  js.Value
	url string

	mu            sync.Mutex
	buf           []byte
	closed        bool
	err           error
	readDeadline  time.Time
	writeDeadline time.Time
	notify        chan struct{}

	onOpen    js.Func
	onMessage js.Func
	onClose   js.Func
	onError   js.Func

	done     chan struct{}
	doneOnce sync.Once
}

// Dial opens url and waits until the WebSocket is open or openTimeout passes.
func Dial(url string, openTimeout time.Duration) (*Conn, error) {
	c := &Conn{url: url, notify: make(chan struct{}, 1), done: make(chan struct{})}
	ws := js.Global().Get("WebSocket").New(url)
	c.ws = ws
	ws.Set("binaryType", "arraybuffer")

	opened := make(chan struct{})
	var once sync.Once

	c.onOpen = js.FuncOf(func(js.Value, []js.Value) any {
		once.Do(func() { close(opened) })
		return nil
	})
	c.onMessage = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 {
			return nil
		}
		data := args[0].Get("data")
		var chunk []byte
		switch data.Type() {
		case js.TypeString:
			chunk = []byte(data.String())
		default:
			u8 := js.Global().Get("Uint8Array").New(data)
			chunk = make([]byte, u8.Length())
			js.CopyBytesToGo(chunk, u8)
		}
		if len(chunk) == 0 {
			return nil
		}
		c.mu.Lock()
		c.buf = append(c.buf, chunk...)
		c.mu.Unlock()
		c.signal()
		return nil
	})
	c.onClose = js.FuncOf(func(js.Value, []js.Value) any {
		c.mu.Lock()
		if !c.closed {
			c.closed = true
			c.err = io.EOF
		}
		c.mu.Unlock()
		c.signal()
		c.finish()
		once.Do(func() { close(opened) })
		return nil
	})
	c.onError = js.FuncOf(func(js.Value, []js.Value) any {
		c.mu.Lock()
		if c.err == nil {
			c.err = errors.New("wsconn: websocket error")
		}
		c.mu.Unlock()
		c.signal()
		return nil
	})

	ws.Set("onopen", c.onOpen)
	ws.Set("onmessage", c.onMessage)
	ws.Set("onclose", c.onClose)
	ws.Set("onerror", c.onError)

	select {
	case <-opened:
	case <-time.After(openTimeout):
		_ = c.Close()
		return nil, errors.New("wsconn: websocket did not open")
	}

	c.mu.Lock()
	closed, err := c.closed, c.err
	c.mu.Unlock()
	if closed {
		if err == nil {
			err = io.EOF
		}
		return nil, err
	}
	return c, nil
}

func (c *Conn) signal() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *Conn) finish() {
	c.doneOnce.Do(func() { close(c.done) })
}

// Done is closed once the WebSocket has closed, for a caller that waits for
// the stream to end.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Text sends p as one text frame, for a protocol that carries control messages
// beside the byte stream.
func (c *Conn) Text(p []byte) error {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return io.ErrClosedPipe
	}
	c.ws.Call("send", string(p))
	return nil
}

// Read returns buffered bytes, waiting for the next message when the buffer is
// empty. It reports EOF once the WebSocket closes.
func (c *Conn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.mu.Unlock()
			return n, nil
		}
		if c.closed {
			err := c.err
			if err == nil {
				err = io.EOF
			}
			c.mu.Unlock()
			return 0, err
		}
		deadline := c.readDeadline
		c.mu.Unlock()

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
		case <-c.notify:
			if timer != nil {
				timer.Stop()
			}
		case <-timeout:
			return 0, timeoutError{}
		}
	}
}

// Write sends p as one binary message.
func (c *Conn) Write(p []byte) (int, error) {
	c.mu.Lock()
	closed, deadline := c.closed, c.writeDeadline
	c.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	if !deadline.IsZero() && time.Now().After(deadline) {
		return 0, timeoutError{}
	}
	u8 := js.Global().Get("Uint8Array").New(len(p))
	js.CopyBytesToJS(u8, p)
	c.ws.Call("send", u8)
	return len(p), nil
}

// Close closes the WebSocket. It is safe to call more than once.
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.err == nil {
		c.err = io.EOF
	}
	c.mu.Unlock()
	c.ws.Call("close")
	c.signal()
	c.finish()
	return nil
}

func (c *Conn) LocalAddr() net.Addr  { return Addr(c.url) }
func (c *Conn) RemoteAddr() net.Addr { return Addr(c.url) }

func (c *Conn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

func (c *Conn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	c.signal()
	return nil
}

func (c *Conn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}
