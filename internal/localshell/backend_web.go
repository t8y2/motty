//go:build js && wasm

package localshell

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strconv"
	"sync"
	"syscall/js"
	"time"

	"motty/internal/termsize"
	"motty/internal/wsconn"
)

// shellStream is the browser side of the relay's shell: writes before the
// WebSocket opens are queued, and reads wait for it. Dialing happens on a
// goroutine because opening a WebSocket needs the page's event loop, which is
// the one that called Start.
type shellStream struct {
	mu      sync.Mutex
	conn    *wsconn.Conn
	pending [][]byte
	resize  *termsize.Size
	closed  bool
	err     error

	ready     chan struct{}
	done      chan struct{}
	readyOnce sync.Once
	doneOnce  sync.Once
}

func newShellStream() *shellStream {
	return &shellStream{ready: make(chan struct{}), done: make(chan struct{})}
}

func (stream *shellStream) attach(conn *wsconn.Conn) {
	stream.mu.Lock()
	if stream.closed {
		stream.mu.Unlock()
		_ = conn.Close()
		return
	}
	stream.conn = conn
	pending := stream.pending
	stream.pending = nil
	resize := stream.resize
	stream.resize = nil
	stream.mu.Unlock()

	stream.readyOnce.Do(func() { close(stream.ready) })
	for _, chunk := range pending {
		_, _ = conn.Write(chunk)
	}
	if resize != nil {
		sendResize(conn, *resize)
	}
}

func (stream *shellStream) fail(err error) {
	stream.mu.Lock()
	if stream.err == nil {
		stream.err = err
	}
	stream.mu.Unlock()
	stream.readyOnce.Do(func() { close(stream.ready) })
	stream.doneOnce.Do(func() { close(stream.done) })
}

func (stream *shellStream) Read(p []byte) (int, error) {
	<-stream.ready
	stream.mu.Lock()
	conn, err := stream.conn, stream.err
	stream.mu.Unlock()
	if conn == nil {
		if err == nil {
			err = io.EOF
		}
		return 0, err
	}
	return conn.Read(p)
}

func (stream *shellStream) Write(p []byte) (int, error) {
	stream.mu.Lock()
	if stream.closed {
		stream.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	if stream.conn == nil {
		stream.pending = append(stream.pending, append([]byte(nil), p...))
		stream.mu.Unlock()
		return len(p), nil
	}
	conn := stream.conn
	stream.mu.Unlock()
	return conn.Write(p)
}

func (stream *shellStream) Close() error {
	stream.mu.Lock()
	if stream.closed {
		stream.mu.Unlock()
		return nil
	}
	stream.closed = true
	conn := stream.conn
	stream.mu.Unlock()
	stream.readyOnce.Do(func() { close(stream.ready) })
	stream.doneOnce.Do(func() { close(stream.done) })
	if conn != nil {
		return conn.Close()
	}
	return nil
}

func (stream *shellStream) resizeTo(size termsize.Size) {
	stream.mu.Lock()
	if stream.conn == nil {
		stream.resize = &size
		stream.mu.Unlock()
		return
	}
	conn := stream.conn
	stream.mu.Unlock()
	sendResize(conn, size)
}

func sendResize(conn *wsconn.Conn, size termsize.Size) {
	message, err := json.Marshal(struct {
		Type string `json:"type"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}{Type: "resize", Cols: size.Cols, Rows: size.Rows})
	if err == nil {
		_ = conn.Text(message)
	}
}

// defaultShell names the shell the relay runs. The page cannot inspect this
// machine, so the name is the relay's own login shell.
func defaultShell() string { return "server" }

// startBackend opens a shell on the machine running the relay. A page cannot
// start a process itself; this is the closest a browser gets to a local
// terminal, and the shell lives beside the relay, not on the viewer's computer.
func startBackend(config Config) (backend, error) {
	base := js.Global().Get("mottyShellURL").String()
	if base == "" {
		return backend{}, errors.New("服务器终端未配置：页面没有给出中继地址")
	}
	token := js.Global().Get("mottyRelayToken").String()
	columns, rows := max(config.Cols, 1), max(config.Rows, 1)
	address := base + "?token=" + url.QueryEscape(token) +
		"&cols=" + strconv.Itoa(columns) + "&rows=" + strconv.Itoa(rows)
	stream := newShellStream()
	go func() {
		conn, err := wsconn.Dial(address, 10*time.Second)
		if err != nil {
			stream.fail(err)
			return
		}
		stream.attach(conn)
	}()
	return backend{
		io:         stream,
		program:    "服务器终端",
		integrated: false,
		resize:     stream.resizeTo,
		wait: func() (int, error) {
			<-stream.done
			stream.mu.Lock()
			defer stream.mu.Unlock()
			return 0, stream.err
		},
		hangup: func() { _ = stream.Close() },
		kill:   func() { _ = stream.Close() },
	}, nil
}
