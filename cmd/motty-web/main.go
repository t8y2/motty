//go:build js && wasm

// Command motty-web is the browser spike: it opens one SSH session through a
// WebSocket relay, feeds the shared terminal emulator, and paints its grid on
// Viva's WebAssembly target.
package main

import (
	"io"
	"net/url"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"

	"motty/internal/term"
	"motty/internal/wsconn"
)

const (
	terminalCols = 110
	terminalRows = 36
	fontSize     = 13.0
)

type state struct {
	mu      sync.Mutex
	term    *term.Terminal
	stdin   io.WriteCloser
	client  *ssh.Client
	session *ssh.Session
	status  string
	invalid *app.Invalidator
}

func main() {
	params := query()
	st := &state{
		term:    term.New(terminalCols, terminalRows, 2000),
		status:  "connecting…",
		invalid: new(app.Invalidator),
	}
	go st.connect(params)
	// The web backend does not yet deliver printable keys through OnKey: the
	// focused text element consumes them as input events. Until Viva's terminal
	// text input is wired, the page forwards single printable characters here.
	js.Global().Set("mottyType", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			st.typeText(args[0].String())
		}
		return nil
	}))

	err := app.RunCanvas(app.Config{
		Title:       "Motty Web (spike)",
		Width:       1100,
		Height:      760,
		ClearColor:  app.Color{Red: 0x0d / 255.0, Green: 0x11 / 255.0, Blue: 0x17 / 255.0, Alpha: 1},
		Paint:       st.paint,
		OnKey:       st.key,
		Invalidator: st.invalid,
	}, nil)
	if err != nil {
		js.Global().Call("alert", err.Error())
	}
}

// query reads the page's parameters: host, port, user, pass, token and an
// optional relay URL. The relay defaults to this page's own /relay.
func query() url.Values {
	location := js.Global().Get("location")
	values, err := url.ParseQuery(strings.TrimPrefix(location.Get("search").String(), "?"))
	if err != nil {
		return url.Values{}
	}
	if values.Get("relay") == "" {
		scheme := "ws"
		if location.Get("protocol").String() == "https:" {
			scheme = "wss"
		}
		values.Set("relay", scheme+"://"+location.Get("host").String()+"/relay")
	}
	return values
}

func (s *state) setStatus(text string) {
	s.mu.Lock()
	s.status = text
	s.mu.Unlock()
	s.invalid.Invalidate()
}

func (s *state) connect(params url.Values) {
	host := value(params, "host", "127.0.0.1")
	port := value(params, "port", "2222")
	user := value(params, "user", "spike")
	pass := value(params, "pass", "secret")
	token := params.Get("token")
	target := host + ":" + port

	relay := params.Get("relay") + "?target=" + url.QueryEscape(target) + "&token=" + url.QueryEscape(token)

	raw, err := wsconn.Dial(relay, 10*time.Second)
	if err != nil {
		s.setStatus("relay: " + err.Error())
		return
	}
	config := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.Password(pass)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, target, config)
	if err != nil {
		_ = raw.Close()
		s.setStatus("ssh: " + err.Error())
		return
	}
	client := ssh.NewClient(conn, chans, reqs)

	session, err := client.NewSession()
	if err != nil {
		_ = client.Close()
		s.setStatus("session: " + err.Error())
		return
	}
	if err := session.RequestPty("xterm-256color", terminalRows, terminalCols, ssh.TerminalModes{}); err != nil {
		_ = client.Close()
		s.setStatus("pty: " + err.Error())
		return
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		_ = client.Close()
		s.setStatus("stdin: " + err.Error())
		return
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		_ = client.Close()
		s.setStatus("stdout: " + err.Error())
		return
	}
	if err := session.Shell(); err != nil {
		_ = client.Close()
		s.setStatus("shell: " + err.Error())
		return
	}

	s.mu.Lock()
	s.client, s.session, s.stdin, s.status = client, session, stdin, ""
	s.mu.Unlock()
	s.invalid.Invalidate()

	buf := make([]byte, 32*1024)
	for {
		n, err := stdout.Read(buf)
		if n > 0 {
			s.feed(buf[:n])
		}
		if err != nil {
			break
		}
	}
	s.setStatus("connection closed")
}

func value(params url.Values, key, fallback string) string {
	if v := params.Get(key); v != "" {
		return v
	}
	return fallback
}

func (s *state) feed(p []byte) {
	s.mu.Lock()
	_, _ = s.term.Write(p)
	s.mu.Unlock()
	s.invalid.Invalidate()
}

func (s *state) typeText(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	stdin := s.stdin
	s.mu.Unlock()
	if stdin != nil {
		_, _ = stdin.Write([]byte(text))
	}
}

func (s *state) key(event gfx.KeyEvent) gfx.EventResult {
	var out []byte
	switch event.Key {
	case gfx.KeyEnter:
		out = []byte("\r")
	case gfx.KeyBackspace:
		out = []byte{0x7f}
	case gfx.KeyTab:
		out = []byte("\t")
	case gfx.KeyEscape:
		out = []byte{0x1b}
	case gfx.KeyUp:
		out = []byte("\x1b[A")
	case gfx.KeyDown:
		out = []byte("\x1b[B")
	case gfx.KeyRight:
		out = []byte("\x1b[C")
	case gfx.KeyLeft:
		out = []byte("\x1b[D")
	case gfx.KeyHome:
		out = []byte("\x1b[H")
	case gfx.KeyEnd:
		out = []byte("\x1b[F")
	case gfx.KeyDelete:
		out = []byte("\x1b[3~")
	case gfx.KeyPageUp:
		out = []byte("\x1b[5~")
	case gfx.KeyPageDown:
		out = []byte("\x1b[6~")
	default:
		if event.Modifiers&gfx.ModifierControl != 0 && len(event.Text) == 1 {
			c := event.Text[0]
			if c >= '@' && c <= '_' {
				out = []byte{c & 0x1f}
			}
		} else if event.Text != "" {
			out = []byte(event.Text)
		}
	}
	if len(out) == 0 {
		return gfx.EventResult{}
	}
	s.mu.Lock()
	stdin := s.stdin
	s.mu.Unlock()
	if stdin != nil {
		_, _ = stdin.Write(out)
	}
	return gfx.EventResult{}
}

func (s *state) paint(canvas *gfx.Canvas, size gfx.Size) {
	background := gfx.RGB(0x0d, 0x11, 0x17)
	canvas.Fill(gfx.Rect{Width: size.Width, Height: size.Height}, background)

	style := gfx.TextStyle{Size: fontSize, Color: gfx.RGB(0xd8, 0xde, 0xe9), Mono: true}
	cellWidth, cellHeight := canvas.MonoCellSize(fontSize, 0)
	left, top := float32(10), float32(10)

	s.mu.Lock()
	cols, rows := s.term.Size()
	lines := make([]string, rows)
	for y := 0; y < rows; y++ {
		row := s.term.Row(y)
		var line strings.Builder
		for x := 0; x < cols && x < len(row.Cells); x++ {
			cell := row.Cells[x]
			if cell.R == 0 {
				line.WriteByte(' ')
			} else {
				line.WriteRune(cell.R)
			}
		}
		lines[y] = line.String()
	}
	cursor := s.term.Cursor()
	status := s.status
	s.mu.Unlock()

	for y, line := range lines {
		canvas.Label(line, gfx.Rect{
			X:      left,
			Y:      top + float32(y)*cellHeight,
			Width:  size.Width - 2*left,
			Height: cellHeight,
		}, style)
	}

	if cursor.Visible && cursor.Y >= 0 && cursor.Y < rows && cursor.X >= 0 && cursor.X < cols {
		canvas.Fill(gfx.Rect{
			X:      left + float32(cursor.X)*cellWidth,
			Y:      top + float32(cursor.Y)*cellHeight + cellHeight - 2,
			Width:  cellWidth,
			Height: 2,
		}, gfx.RGB(0x7a, 0xa2, 0xf7))
	}

	if status != "" {
		canvas.Label(status, gfx.Rect{
			X:      left,
			Y:      top + float32(rows)*cellHeight + 6,
			Width:  size.Width - 2*left,
			Height: cellHeight,
		}, gfx.TextStyle{Size: fontSize, Color: gfx.RGB(0xf0, 0x8a, 0x8a)})
	}
}
