package proxmox

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

func (c *Client) websocket(ctx context.Context, address string) (net.Conn, error) {
	ctx, done := c.operation(ctx)
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var failed *session
	for {
		s, err := c.credentials(ctx, failed)
		if err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		var stop func()
		d := websocket.Dialer{TLSClientConfig: c.tls, Subprotocols: []string{"binary"}, NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			raw, err := c.cfg.Dial(ctx, network, addr)
			if err == nil {
				stop = interrupt(ctx, raw)
			}
			return raw, err
		}}
		ws, resp, err := d.DialContext(ctx, address, c.headers(s, false))
		if stop != nil {
			stop()
		}
		if err == nil {
			ws.SetReadLimit(16 << 20)
			return &wsStream{Conn: ws.UnderlyingConn(), ws: ws}, nil
		}
		if resp != nil {
			resp.Body.Close()
			if resp.StatusCode == 401 && failed == nil && s != nil {
				failed = s
				continue
			}
		}
		return nil, err
	}
}

// wsStream preserves unread bytes within a message across short RFB reads.
type wsStream struct {
	net.Conn
	ws          *websocket.Conn
	read, write sync.Mutex
	message     io.Reader
}

func (w *wsStream) Read(p []byte) (int, error) {
	w.read.Lock()
	defer w.read.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if w.message == nil {
			kind, r, err := w.ws.NextReader()
			if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				return 0, io.EOF
			}
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				return 0, errors.New("proxmox: expected binary VNC data")
			}
			w.message = r
		}
		n, err := w.message.Read(p)
		if err == io.EOF {
			w.message = nil
			if n == 0 {
				continue
			}
			err = nil
		}
		return n, err
	}
}
func (w *wsStream) Write(p []byte) (int, error) {
	w.write.Lock()
	defer w.write.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if err := w.ws.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (w *wsStream) SetWriteDeadline(deadline time.Time) error {
	if err := w.Conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	w.write.Lock()
	defer w.write.Unlock()
	return w.ws.SetWriteDeadline(deadline)
}
func (w *wsStream) SetDeadline(deadline time.Time) error {
	if err := w.SetReadDeadline(deadline); err != nil {
		return err
	}
	return w.SetWriteDeadline(deadline)
}
