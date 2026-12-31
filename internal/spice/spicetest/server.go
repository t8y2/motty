// Package spicetest provides a small in-process SPICE server for protocol
// tests. It implements the link handshake, ticket authentication, the main,
// display, inputs and cursor channel framing, and the vdagent clipboard and
// resize messages tests need. It is not a complete SPICE server.
package spicetest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	channelMain    = 1
	channelDisplay = 2
	channelInputs  = 3
	channelCursor  = 4
	channelWebDAV  = 11

	linkOK          = 0
	linkNeedSecured = 5
	linkPermission  = 7

	commonCapAuthSelection = 0
	commonCapAuthSpice     = 1
	commonCapMiniHeader    = 3

	msgSetAck      = 3
	msgPing        = 4
	msgDisconnect  = 6
	msgList        = 8
	msgcAckSync    = 1
	msgcAck        = 2
	msgcPong       = 3
	msgMainInit    = 103
	msgMainChans   = 104
	msgMainMouse   = 105
	msgMainMMTime  = 106
	msgMainName    = 113
	msgMainUUID    = 114
	msgMainAgentOn = 107
	msgMainAgentDt = 109
	msgMainAgentTk = 110
	msgMainACt     = 115
	msgcAttach     = 104
	msgcMouseReq   = 105
	msgcAgentStart = 106
	msgcAgentData  = 107
	msgcAgentToken = 108
	msgDisplayMode = 101
	msgDisplayFill = 302
	msgInputsInit  = 101
	msgCursorInit  = 101
	msgCursorReset = 102
	msgCursorSet   = 103
	msgCursorMove  = 104
	msgCursorHide  = 105
	msgCursorTrail = 106
	msgCursorInv1  = 107
	msgCursorInvA  = 108
)

// Config describes the server a test wants.
type Config struct {
	// Password is the expected ticket password. Even an empty password must
	// arrive as an encrypted NUL-terminated string.
	Password string
	// RequireTLS makes the plaintext link reply with NEED_SECURED.
	RequireTLS bool
	// TLSConfig, when set, wraps every accepted connection in TLS.
	TLSConfig *tls.Config
	// MiniHeader negotiates the six-byte message header.
	MiniHeader bool
	// AuthSelection advertises and requires the AUTH_SELECTION mechanism.
	AuthSelection bool
	// SASLOnly advertises only SASL authentication.
	SASLOnly bool
	// Agent turns on the guest agent in MAIN_INIT.
	Agent bool
	// AgentTokens are the initial main-channel tokens for agent messages.
	AgentTokens uint32
	// Cursor advertises the cursor channel.
	Cursor bool
	// WebDAV advertises an open guest WebDAV port.
	WebDAV bool
	// MouseMode is the initial mouse mode: 1 server, 2 client. Zero is 1.
	MouseMode uint32
	// AcceptClientMode makes the server grant client mouse mode when the
	// client asks for it; otherwise it keeps MouseMode.
	AcceptClientMode bool
	// DisplayWidth and DisplayHeight, when non-zero, make the display channel
	// send MODE and a solid fill after the client's init message.
	DisplayWidth, DisplayHeight int
	// Fill is the BGRA pixel word of the initial fill; zero is 0x00ff0000 (red).
	Fill uint32
}

// Message is one framed channel message.
type Message struct {
	Type uint16
	Data []byte
}

// AgentMessage is one reassembled vdagent message sent by the client.
type AgentMessage struct {
	Type uint32
	Data []byte
}

// Channel is one server-side SPICE channel connection.
type Channel struct {
	Kind byte
	ID   byte

	conn net.Conn
	mini bool

	wmu    sync.Mutex
	serial uint64
	closed bool

	msgs chan Message
}

func (c *Channel) String() string { return fmt.Sprintf("channel %d", c.Kind) }

// Messages returns the framed messages received from the client.
func (c *Channel) Messages() <-chan Message { return c.msgs }

// Send writes one server message with the negotiated header form.
func (c *Channel) Send(typ uint16, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed {
		return errors.New("spicetest: channel closed")
	}
	var hdr [18]byte
	n := 6
	if c.mini {
		binary.LittleEndian.PutUint16(hdr[0:2], typ)
		binary.LittleEndian.PutUint32(hdr[2:6], uint32(len(payload)))
	} else {
		n = 18
		c.serial++
		binary.LittleEndian.PutUint64(hdr[0:8], c.serial)
		binary.LittleEndian.PutUint16(hdr[8:10], typ)
		binary.LittleEndian.PutUint32(hdr[10:14], uint32(len(payload)))
	}
	if err := writeFull(c.conn, hdr[:n]); err != nil {
		return err
	}
	return writeFull(c.conn, payload)
}

// SendMode sends a display MODE message that creates a 32-bit primary surface.
func (c *Channel) SendMode(width, height int) error {
	var data [12]byte
	binary.LittleEndian.PutUint32(data[0:4], uint32(width))
	binary.LittleEndian.PutUint32(data[4:8], uint32(height))
	binary.LittleEndian.PutUint32(data[8:12], 32)
	return c.Send(msgDisplayMode, data[:])
}

// SendFill sends a DRAW_FILL covering the whole surface with a solid colour
// word (0x00RRGGBB).
func (c *Channel) SendFill(width, height int, color uint32) error {
	// DisplayBase: surface_id, box, clip(type=NONE)
	// Fill: brush (type=SOLID, color), ropd, QMask(flags=0,pos,ptr)
	// Pointers are offsets from the start of the message.
	var msg []byte
	put32 := func(v uint32) {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], v)
		msg = append(msg, b[:]...)
	}
	put32(0) // surface id
	put32(0)
	put32(0)
	put32(uint32(height))
	put32(uint32(width)) // Rect top,left,bottom,right
	msg = append(msg, 0) // clip type none
	msg = append(msg, 1) // brush type solid
	put32(color)         // brush color
	put32(0x00cc)        // ropd COPY
	msg = append(msg, 0) // mask flags
	put32(0)
	put32(0) // mask pos x,y? Point two i32
	put32(0) // mask bitmap ptr null
	return c.Send(msgDisplayFill, msg)
}

// SendCursorSet sends a CURSOR_SET with an ALPHA 32-bit cursor. The payload is
// a width*height stream of BGRA bytes, top down.
func (c *Channel) SendCursorSet(x, y int16, width, height int, hotX, hotY uint16, bgra []byte) error {
	var msg []byte
	put16 := func(v uint16) {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], v)
		msg = append(msg, b[:]...)
	}
	put64 := func(v uint64) {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], v)
		msg = append(msg, b[:]...)
	}
	put16(uint16(x))
	put16(uint16(y))     // position
	msg = append(msg, 1) // visible
	put16(0)             // flags
	put64(7)             // unique
	msg = append(msg, 0) // ALPHA
	put16(uint16(width))
	put16(uint16(height))
	put16(hotX)
	put16(hotY)
	msg = append(msg, bgra...)
	return c.Send(msgCursorSet, msg)
}

// Server is a running fake SPICE server.
type Server struct {
	cfg     Config
	key     *rsa.PrivateKey
	pubKey  []byte
	ln      net.Listener
	addr    string
	closeCh chan struct{}
	once    sync.Once

	mu       sync.Mutex
	conns    map[net.Conn]struct{}
	channels map[byte]*Channel

	agentMsgs chan AgentMessage
	agentMu   sync.Mutex
	agentBuf  []byte
}

// Start listens on a loopback port and begins accepting connections.
func Start(cfg Config) (*Server, error) {
	if cfg.MouseMode == 0 {
		cfg.MouseMode = 1
	}
	if cfg.Fill == 0 {
		cfg.Fill = 0x00ff0000
	}
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	if len(der) != 162 {
		return nil, fmt.Errorf("spicetest: RSA public key DER is %d bytes, want 162", len(der))
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, key: key, pubKey: der, ln: ln, addr: ln.Addr().String(),
		closeCh: make(chan struct{}), conns: map[net.Conn]struct{}{},
		channels: map[byte]*Channel{}, agentMsgs: make(chan AgentMessage, 64),
	}
	go s.acceptLoop()
	return s, nil
}

// Addr is the host:port the server listens on.
func (s *Server) Addr() string { return s.addr }

// AgentMessages returns the vdagent messages the client sent.
func (s *Server) AgentMessages() <-chan AgentMessage { return s.agentMsgs }

// SendAgent sends a vdagent message to the client over the main channel.
func (s *Server) SendAgent(typ uint32, payload []byte) error {
	main, err := s.WaitChannel(channelMain, time.Second)
	if err != nil {
		return err
	}
	all := make([]byte, 20+len(payload))
	binary.LittleEndian.PutUint32(all[0:4], 1) // protocol
	binary.LittleEndian.PutUint32(all[4:8], typ)
	binary.LittleEndian.PutUint32(all[16:20], uint32(len(payload)))
	copy(all[20:], payload)
	for len(all) > 0 {
		n := min(len(all), 2048)
		if err := main.Send(msgMainAgentDt, all[:n]); err != nil {
			return err
		}
		all = all[n:]
	}
	return nil
}

// WaitChannel waits for a channel of the given kind to finish its handshake.
func (s *Server) WaitChannel(kind byte, timeout time.Duration) (*Channel, error) {
	deadline := time.Now().Add(timeout)
	for {
		s.mu.Lock()
		ch := s.channels[kind]
		s.mu.Unlock()
		if ch != nil {
			return ch, nil
		}
		select {
		case <-s.closeCh:
			return nil, errors.New("spicetest: server closed")
		default:
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("spicetest: channel %d did not connect", kind)
		}
		time.Sleep(time.Millisecond)
	}
}

// Close stops the listener and all connections.
func (s *Server) Close() {
	s.once.Do(func() {
		close(s.closeCh)
		_ = s.ln.Close()
		s.mu.Lock()
		for conn := range s.conns {
			_ = conn.Close()
		}
		for _, ch := range s.channels {
			ch.wmu.Lock()
			ch.closed = true
			ch.wmu.Unlock()
		}
		s.mu.Unlock()
	})
}

func (s *Server) acceptLoop() {
	for {
		raw, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[raw] = struct{}{}
		s.mu.Unlock()
		go s.handleConn(raw)
	}
}

func (s *Server) removeConn(conn net.Conn) {
	s.mu.Lock()
	delete(s.conns, conn)
	for _, ch := range s.channels {
		if ch.conn == conn {
			ch.wmu.Lock()
			ch.closed = true
			ch.wmu.Unlock()
		}
	}
	s.mu.Unlock()
	_ = conn.Close()
}

func (s *Server) handleConn(raw net.Conn) {
	conn := raw
	if s.cfg.TLSConfig != nil {
		t := tls.Server(raw, s.cfg.TLSConfig)
		if err := t.Handshake(); err != nil {
			s.removeConn(raw)
			return
		}
		conn = t
	}
	defer s.removeConn(conn)

	var hdr [16]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return
	}
	if string(hdr[0:4]) != "REDQ" {
		return
	}
	size := binary.LittleEndian.Uint32(hdr[12:16])
	if size < 18 || size > 1<<20 {
		return
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(conn, body); err != nil {
		return
	}
	channelType := body[4]
	channelID := body[5]
	if s.cfg.RequireTLS && s.cfg.TLSConfig == nil {
		_ = writeLinkReply(conn, linkNeedSecured, nil, nil, nil)
		return
	}
	if err := s.authenticate(conn); err != nil {
		return
	}
	ch := &Channel{Kind: channelType, ID: channelID, conn: conn, mini: s.cfg.MiniHeader, msgs: make(chan Message, 1024)}
	s.mu.Lock()
	s.channels[channelType] = ch
	s.mu.Unlock()
	switch channelType {
	case channelMain:
		s.serveMain(ch)
	case channelDisplay:
		s.serveDisplay(ch)
	case channelInputs:
		s.serveInputs(ch)
	case channelCursor:
		s.recordMessages(ch)
	case channelWebDAV:
		name := "org.spice-space.webdav.0\x00"
		init := binary.LittleEndian.AppendUint32(nil, uint32(len(name)))
		init = binary.LittleEndian.AppendUint32(init, 9)
		if ch.Send(201, append(append(init, 1), name...)) == nil {
			s.recordMessages(ch)
		}
	}
}

func writeLinkReply(conn net.Conn, code uint32, pubKey []byte, commonCaps, channelCaps []uint32) error {
	body := make([]byte, 178+4*(len(commonCaps)+len(channelCaps)))
	binary.LittleEndian.PutUint32(body[0:4], code)
	copy(body[4:166], pubKey)
	binary.LittleEndian.PutUint32(body[166:170], uint32(len(commonCaps)))
	binary.LittleEndian.PutUint32(body[170:174], uint32(len(channelCaps)))
	binary.LittleEndian.PutUint32(body[174:178], 178)
	off := 178
	for _, word := range commonCaps {
		binary.LittleEndian.PutUint32(body[off:off+4], word)
		off += 4
	}
	for _, word := range channelCaps {
		binary.LittleEndian.PutUint32(body[off:off+4], word)
		off += 4
	}
	var hdr [16]byte
	copy(hdr[0:4], "REDQ")
	binary.LittleEndian.PutUint32(hdr[4:8], 2)
	binary.LittleEndian.PutUint32(hdr[8:12], 2)
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(body)))
	if err := writeFull(conn, hdr[:]); err != nil {
		return err
	}
	return writeFull(conn, body)
}

func (s *Server) authenticate(conn net.Conn) error {
	var common uint32
	if s.cfg.SASLOnly {
		common |= 1 << commonCapAuthSelection
		common |= 1 << 2 // SPICE_COMMON_CAP_AUTH_SASL
	} else {
		common |= 1 << commonCapAuthSpice
		if s.cfg.AuthSelection {
			common |= 1 << commonCapAuthSelection
		}
	}
	if s.cfg.MiniHeader {
		common |= 1 << commonCapMiniHeader
	}
	if err := writeLinkReply(conn, linkOK, s.pubKey, []uint32{common}, nil); err != nil {
		return err
	}
	if s.cfg.AuthSelection && !s.cfg.SASLOnly {
		var mech [4]byte
		if _, err := io.ReadFull(conn, mech[:]); err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(mech[:]) != commonCapAuthSpice {
			var res [4]byte
			binary.LittleEndian.PutUint32(res[:], linkPermission)
			_, _ = conn.Write(res[:])
			return errors.New("spicetest: unsupported mechanism")
		}
	}
	ticket := make([]byte, 128)
	if _, err := io.ReadFull(conn, ticket); err != nil {
		return err
	}
	var result [4]byte
	plain, err := rsa.DecryptOAEP(sha1.New(), rand.Reader, s.key, ticket, nil)
	if err != nil || string(plain) != s.cfg.Password+"\x00" {
		binary.LittleEndian.PutUint32(result[:], linkPermission)
		_, _ = conn.Write(result[:])
		return errors.New("spicetest: wrong ticket")
	}
	binary.LittleEndian.PutUint32(result[:], linkOK)
	_, err = conn.Write(result[:])
	return err
}

func (s *Server) serveMain(ch *Channel) {
	var init [32]byte
	binary.LittleEndian.PutUint32(init[0:4], 0x12345678)
	binary.LittleEndian.PutUint32(init[4:8], 1)
	binary.LittleEndian.PutUint32(init[8:12], 3) // server and client mouse modes
	binary.LittleEndian.PutUint32(init[12:16], s.cfg.MouseMode)
	if s.cfg.Agent {
		binary.LittleEndian.PutUint32(init[16:20], 1)
		tokens := s.cfg.AgentTokens
		if tokens == 0 {
			tokens = 4096
		}
		binary.LittleEndian.PutUint32(init[20:24], tokens)
	}
	if err := ch.Send(msgMainInit, init[:]); err != nil {
		return
	}
	name := []byte("fake-spice")
	nameMsg := make([]byte, 4+len(name))
	binary.LittleEndian.PutUint32(nameMsg[0:4], uint32(len(name)))
	copy(nameMsg[4:], name)
	if err := ch.Send(msgMainName, nameMsg); err != nil {
		return
	}
	for {
		msg, err := readMessage(ch)
		if err != nil {
			return
		}
		switch msg.Type {
		case msgcAttach:
			kinds := []byte{channelMain, channelDisplay, channelInputs}
			if s.cfg.Cursor {
				kinds = append(kinds, channelCursor)
			}
			if s.cfg.WebDAV {
				kinds = append(kinds, channelWebDAV)
			}
			list := make([]byte, 4+2*len(kinds))
			binary.LittleEndian.PutUint32(list[0:4], uint32(len(kinds)))
			for i, kind := range kinds {
				list[4+2*i] = kind
				list[5+2*i] = 0
			}
			if ch.Send(msgMainChans, list) != nil {
				return
			}
		case msgcMouseReq:
			if len(msg.Data) >= 4 {
				mode := uint16(s.cfg.MouseMode)
				if s.cfg.AcceptClientMode {
					mode = uint16(binary.LittleEndian.Uint32(msg.Data[0:4]))
				}
				var reply [4]byte
				binary.LittleEndian.PutUint16(reply[0:2], 3)
				binary.LittleEndian.PutUint16(reply[2:4], mode)
				if ch.Send(msgMainMouse, reply[:]) != nil {
					return
				}
			}
		case msgcAgentData:
			s.appendAgentData(msg.Data)
		}
		select {
		case ch.msgs <- msg:
		default:
		}
	}
}

func (s *Server) appendAgentData(data []byte) {
	s.agentMu.Lock()
	s.agentBuf = append(s.agentBuf, data...)
	var out []AgentMessage
	for len(s.agentBuf) >= 20 {
		size := binary.LittleEndian.Uint32(s.agentBuf[16:20])
		if size > 8<<20 {
			s.agentBuf = s.agentBuf[:0]
			break
		}
		if len(s.agentBuf) < 20+int(size) {
			break
		}
		typ := binary.LittleEndian.Uint32(s.agentBuf[4:8])
		payload := append([]byte(nil), s.agentBuf[20:20+int(size)]...)
		out = append(out, AgentMessage{Type: typ, Data: payload})
		s.agentBuf = s.agentBuf[20+int(size):]
	}
	if len(s.agentBuf) == 0 {
		s.agentBuf = nil
	}
	s.agentMu.Unlock()
	for _, msg := range out {
		select {
		case s.agentMsgs <- msg:
		default:
		}
	}
}

func (s *Server) serveDisplay(ch *Channel) {
	first := true
	for {
		msg, err := readMessage(ch)
		if err != nil {
			return
		}
		if first && msg.Type == 101 && len(msg.Data) >= 14 {
			first = false
			if s.cfg.DisplayWidth > 0 && s.cfg.DisplayHeight > 0 {
				if ch.SendMode(s.cfg.DisplayWidth, s.cfg.DisplayHeight) != nil {
					return
				}
				if ch.SendFill(s.cfg.DisplayWidth, s.cfg.DisplayHeight, s.cfg.Fill) != nil {
					return
				}
			}
		}
		select {
		case ch.msgs <- msg:
		default:
		}
	}
}

func (s *Server) serveInputs(ch *Channel) {
	// INPUTS_INIT carries keyboard_modifier_flags (uint16).
	_ = ch.Send(msgInputsInit, []byte{0, 0})
	for {
		msg, err := readMessage(ch)
		if err != nil {
			return
		}
		select {
		case ch.msgs <- msg:
		default:
		}
	}
}

func (s *Server) recordMessages(ch *Channel) {
	for {
		msg, err := readMessage(ch)
		if err != nil {
			return
		}
		select {
		case ch.msgs <- msg:
		default:
		}
	}
}

func readMessage(ch *Channel) (Message, error) {
	var typ uint16
	var size uint32
	if ch.mini {
		var hdr [6]byte
		if _, err := io.ReadFull(ch.conn, hdr[:]); err != nil {
			return Message{}, err
		}
		typ = binary.LittleEndian.Uint16(hdr[0:2])
		size = binary.LittleEndian.Uint32(hdr[2:6])
	} else {
		var hdr [18]byte
		if _, err := io.ReadFull(ch.conn, hdr[:]); err != nil {
			return Message{}, err
		}
		typ = binary.LittleEndian.Uint16(hdr[8:10])
		size = binary.LittleEndian.Uint32(hdr[10:14])
	}
	if size > 32<<20 {
		return Message{}, fmt.Errorf("spicetest: message too large")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(ch.conn, data); err != nil {
		return Message{}, err
	}
	return Message{Type: typ, Data: data}, nil
}

func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}
