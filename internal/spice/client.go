package spice

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"unicode/utf8"
)

// Options configure a SPICE connection.
type Options struct {
	// Address is the host:port of the SPICE server (its plain port, or its
	// TLS port when TLS is set).
	Address string
	// Dialer opens the byte stream to the server. Nil uses net.Dialer.
	Dialer func(ctx context.Context, network, address string) (net.Conn, error)
	// TLS connects straight to the server's TLS port and runs the TLS
	// handshake before any SPICE bytes, which is how SPICE uses TLS.
	TLS bool
	// Password is the ticket password, empty when none is known.
	Password string
	// AskPassword is called when the server refused an empty ticket, to get
	// the password and try once more. An error ends the connection.
	AskPassword func() (string, error)
	// VerifyCertificate checks the server's DER certificate during the TLS
	// handshake, before any password is sent. Nil verifies against the system
	// roots and the address's host name.
	VerifyCertificate func(address string, der []byte) error
	// Notify is called from any goroutine when something changed: pixels,
	// clipboard, pointer shape or the end of the connection. It must not block.
	Notify func()
	// Clipboard starts with clipboard sharing on.
	Clipboard bool
}

// Presenter receives the picture, as desktop.Presenter does.
type Presenter interface {
	Resize(width, height int)
	Update(x, y, width, height int, pix []byte, stride int)
}

// Button masks in SPICE mouse messages.
const (
	ButtonMaskLeft   = mouseMaskLeft
	ButtonMaskMiddle = mouseMaskMiddle
	ButtonMaskRight  = mouseMaskRight
	ButtonMaskUp     = mouseMaskUp
	ButtonMaskDown   = mouseMaskDown
	ButtonMaskSide   = mouseMaskSide
	ButtonMaskExtra  = mouseMaskExtra
)

// Mouse buttons in press and release messages.
const (
	ButtonLeft   = mouseButtonLeft
	ButtonMiddle = mouseButtonMiddle
	ButtonRight  = mouseButtonRight
	ButtonUp     = mouseButtonUp
	ButtonDown   = mouseButtonDown
	ButtonSide   = mouseButtonSide
	ButtonExtra  = mouseButtonExtra
)

// Mouse modes reported by the main channel.
const (
	MouseModeServer = mouseModeServer
	MouseModeClient = mouseModeClient
)

const (
	maxAgentMessage = 8 << 20
	agentCapsWords  = 1
	agentHeaderSize = vdAgentMessageHeader
)

// Client is one SPICE connection: the main, display, inputs and cursor
// channels, clipboard and display resize through the guest agent, and the
// decoded picture.
type Client struct {
	opts Options
	ctx  context.Context

	cancel     context.CancelFunc
	done       chan struct{}
	closeOnce  sync.Once
	finishOnce sync.Once

	mu             sync.Mutex
	err            error
	closed         bool
	active         bool
	pendingNotify  bool
	mouseSupported uint32
	mouseMode      uint32
	serverName     string
	sessionID      uint32

	main    *mainChannel
	display *display
	inputs  *inputsState
	cursor  *cursorState

	chansMu sync.Mutex
	chans   []*channelConn

	agentMu         sync.Mutex
	nextTransfer    uint32
	transfer        *fileTransfer
	dav             *davChannel
	files           *fileClipboard
	agentConnected  bool
	agentCapsReady  bool
	agentCaps       []uint32
	agentTokens     int
	agentQueue      [][]byte
	agentRecv       []byte
	sharing         bool
	localClipboard  string
	hasLocal        bool
	remoteClipboard string
	hasRemote       bool
}

// Open connects all the channels the server offers that the client needs.
// It returns ErrAuthFailed when the ticket was refused, ErrNeedTLS when the
// server requires TLS and TLS was off, ErrSASLUnsupported when only SASL is
// offered, or another error when the connection failed.
func Open(ctx context.Context, opts Options) (*Client, error) {
	client := &Client{
		opts:    opts,
		done:    make(chan struct{}),
		active:  true,
		sharing: opts.Clipboard,
	}
	openCtx, cancel := context.WithCancel(ctx)
	client.ctx = openCtx
	client.cancel = cancel
	if err := client.open(openCtx); err != nil {
		cancel()
		client.closeChannels()
		client.finish(err)
		return nil, err
	}
	return client, nil
}

func (c *Client) open(ctx context.Context) error {
	if c.opts.Address == "" {
		return errors.New("spice: no address")
	}
	password := c.opts.Password
	asked := false
	var mainConn *channelConn
	for {
		cc, _, err := c.dialLink(ctx, 0, channelMain, 0, []int{mainCapNameAndUUID, mainCapAgentConnectedTokens}, password)
		if err != nil {
			if errors.Is(err, ErrAuthFailed) && !asked && password == "" && c.opts.AskPassword != nil {
				asked = true
				pw, aerr := c.opts.AskPassword()
				if aerr != nil {
					return aerr
				}
				password = pw
				continue
			}
			return err
		}
		mainConn = cc
		break
	}
	c.addChannel(mainConn)
	main := &mainChannel{
		client:     c,
		cc:         mainConn,
		initCh:     make(chan mainInit, 1),
		channelsCh: make(chan []channelID, 1),
	}
	c.main = main
	mainConn.handle = main.handle
	go mainConn.readLoop()

	var init mainInit
	select {
	case init = <-main.initCh:
	case <-c.done:
		return c.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
	c.mu.Lock()
	c.sessionID = init.sessionID
	c.mu.Unlock()

	// Attach channels makes the server send its channel list.
	if err := mainConn.writeFrame(msgcMainAttachChannels, nil); err != nil {
		return err
	}
	var list []channelID
	select {
	case list = <-main.channelsCh:
	case <-c.done:
		return c.Err()
	case <-ctx.Done():
		return ctx.Err()
	}

	displayID, hasDisplay := findChannel(list, channelDisplay)
	inputsID, hasInputs := findChannel(list, channelInputs)
	cursorID, hasCursor := findChannel(list, channelCursor)
	if !hasDisplay {
		return errors.New("spice: the server offers no display channel")
	}
	if !hasInputs {
		return errors.New("spice: the server offers no inputs channel")
	}

	// Display channel.
	dConn, dReply, err := c.dialLink(ctx, init.sessionID, channelDisplay, displayID, []int{displayCapMonitorsConfig, displayCapLZ4Compression, displayCapPrefCompression}, password)
	if err != nil {
		return err
	}
	c.addChannel(dConn)
	disp := newDisplay(c, dConn)
	c.display = disp
	dConn.handle = disp.handle
	go dConn.readLoop()
	if err := disp.start(ctx, dReply); err != nil {
		return err
	}

	// Inputs channel.
	iConn, _, err := c.dialLink(ctx, init.sessionID, channelInputs, inputsID, nil, password)
	if err != nil {
		return err
	}
	c.addChannel(iConn)
	in := newInputsState(c, iConn)
	c.inputs = in
	iConn.handle = in.handle
	go iConn.readLoop()

	// Cursor channel.
	if hasCursor {
		cc, _, cerr := c.dialLink(ctx, init.sessionID, channelCursor, cursorID, nil, password)
		if cerr != nil {
			return cerr
		}
		c.addChannel(cc)
		cur := newCursorState(c, cc)
		c.cursor = cur
		cc.handle = cur.handle
		go cc.readLoop()
	}

	// WebDAV is optional. A guest without the port can still take drops.
	if id, ok := findChannel(list, channelWebDAV); ok {
		if cc, _, err := c.dialLink(ctx, init.sessionID, channelWebDAV, id, nil, password); err == nil {
			c.addChannel(cc)
			d := newDAVChannel(cc)
			c.agentMu.Lock()
			c.dav = d
			c.agentMu.Unlock()
			cc.handle = d.handle
			go cc.readLoop()
		}
	}
	return nil
}

func (c *Client) addChannel(cc *channelConn) {
	c.chansMu.Lock()
	c.chans = append(c.chans, cc)
	c.chansMu.Unlock()
}

func (c *Client) closeChannels() {
	c.chansMu.Lock()
	chans := append([]*channelConn(nil), c.chans...)
	c.chansMu.Unlock()
	for _, cc := range chans {
		cc.close()
	}
}

func findChannel(list []channelID, kind channelType) (uint8, bool) {
	id, ok := uint8(0), false
	for _, entry := range list {
		if entry.kind == byte(kind) {
			if !ok || entry.id < id {
				id, ok = entry.id, true
			}
		}
	}
	return id, ok
}

// channelEnded is called by a channel's read loop when it stops.
func (c *Client) channelEnded(cc *channelConn, err error) {
	if cc.kind == channelWebDAV {
		cc.close()
		c.agentMu.Lock()
		c.clearFilesLocked()
		c.agentMu.Unlock()
		return
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return
	}
	if err == nil {
		err = errors.New("spice: connection closed by the server")
	}
	if errors.Is(err, net.ErrClosed) {
		return
	}
	c.finish(err)
}

// finish records err and closes everything once.
func (c *Client) finish(err error) {
	c.finishOnce.Do(func() {
		c.mu.Lock()
		if err == nil {
			err = c.err
		} else if c.err == nil {
			c.err = err
		}
		c.mu.Unlock()
		if c.cancel != nil {
			c.cancel()
		}
		c.closeChannels()
		close(c.done)
		c.notify()
	})
}

// Close ends the connection. It is safe to call more than once.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		if c.cancel != nil {
			c.cancel()
		}
		c.closeChannels()
		c.finish(nil)
	})
	return nil
}

// Done is closed when the connection has ended.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err returns why the connection ended, nil when Close was called.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Name is the server's name from the main channel, if it sent one.
func (c *Client) Name() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serverName
}

// Encrypted reports whether the session's traffic is protected: TLS on the
// SPICE channel itself, or a stream the caller said is already protected.
func (c *Client) Encrypted() bool { return c.opts.TLS }

// Size is the current picture size, zero before the first surface.
func (c *Client) Size() (width, height int) { return c.display.Size() }

// Present brings dst up to date.
func (c *Client) Present(dst Presenter) bool { return c.display.Present(dst) }

// Snapshot copies the current picture into dst.
func (c *Client) Snapshot(dst []byte) ([]byte, int, int) { return c.display.Snapshot(dst) }

// SetActive tells the client whether anyone can see the picture. While it is
// false the protocol keeps running and the picture stays current, but no
// change notification is delivered until it is active again.
func (c *Client) SetActive(active bool) {
	c.mu.Lock()
	c.active = active
	wake := active && c.pendingNotify
	if active {
		c.pendingNotify = false
	}
	c.mu.Unlock()
	if wake {
		c.notify()
	}
}

func (c *Client) frameChanged() {
	c.mu.Lock()
	active := c.active
	if !active {
		c.pendingNotify = true
	}
	c.mu.Unlock()
	if active {
		c.notify()
	}
}

func (c *Client) notify() {
	if c.opts.Notify != nil {
		c.opts.Notify()
	}
}

// MouseMode is the mouse mode currently in effect.
func (c *Client) MouseMode() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mouseMode
}

func (c *Client) setMouseMode(supported, current uint32) {
	c.mu.Lock()
	c.mouseSupported = supported
	changed := c.mouseMode != current
	c.mouseMode = current
	c.mu.Unlock()
	if changed {
		c.notify()
	}
	if c.main != nil && supported&mouseModeClient != 0 && current != mouseModeClient {
		var buf [4]byte
		binary.LittleEndian.PutUint32(buf[:], mouseModeClient)
		_ = c.main.cc.writeFrame(msgcMainMouseModeReq, buf[:])
	}
}

// Inputs.
func (c *Client) sendInputs(typ uint16, payload []byte) error {
	c.mu.Lock()
	in := c.inputs
	c.mu.Unlock()
	if in == nil {
		return errors.New("spice: inputs channel is not open")
	}
	return in.cc.writeFrame(typ, payload)
}

// KeyDown presses a PC XT set 1 scancode; extended (0xe0-prefixed) keys drop
// the prefix and set bit 8, as spice-gtk's API does.
func (c *Client) KeyDown(code uint32) error {
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], makeScancode(code, false))
	return c.sendInputs(msgcInputsKeyDown, buf[:])
}

// KeyUp releases a key scancode (see KeyDown).
func (c *Client) KeyUp(code uint32) error {
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], makeScancode(code, true))
	return c.sendInputs(msgcInputsKeyUp, buf[:])
}

// MousePosition reports the absolute pointer position (client mouse mode).
func (c *Client) MousePosition(x, y int, buttons uint8, displayID uint8) error {
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	var buf [11]byte
	binary.LittleEndian.PutUint32(buf[0:4], uint32(x))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(y))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(buttons))
	buf[10] = displayID
	return c.sendInputs(msgcInputsMousePosition, buf[:])
}

// MouseMotion reports a relative pointer movement (server mouse mode).
func (c *Client) MouseMotion(dx, dy int, buttons uint8) error {
	var buf [10]byte
	binary.LittleEndian.PutUint32(buf[0:4], uint32(int32(dx)))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(int32(dy)))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(buttons))
	return c.sendInputs(msgcInputsMouseMotion, buf[:])
}

// MousePress presses a button; buttons is the resulting mask of buttons held.
func (c *Client) MousePress(button uint8, buttons uint8) error {
	return c.sendInputs(msgcInputsMousePress, []byte{button, buttons, 0})
}

// MouseRelease releases a button; buttons is the resulting mask of buttons held.
func (c *Client) MouseRelease(button uint8, buttons uint8) error {
	return c.sendInputs(msgcInputsMouseRelease, []byte{button, buttons, 0})
}

func makeScancode(code uint32, release bool) uint32 {
	code &= 0x37f
	if release {
		code |= 0x80
	}
	if code < 0x100 {
		return code
	}
	return 0xe0 | ((code - 0x100) << 8)
}

// Agent and clipboard.

// SetClipboardSharing turns the clipboard exchange on or off.
func (c *Client) SetClipboardSharing(shared bool) {
	c.agentMu.Lock()
	c.sharing = shared
	if !shared {
		c.clearFilesLocked()
		c.cancelTransferLocked()
		c.remoteClipboard, c.hasRemote = "", false
		c.localClipboard, c.hasLocal = "", false
	} else if c.agentConnected && c.hasAgentCap(vdAgentCapClipboardByDemand) {
		c.queueClipboardLocked(vdAgentClipboardReq, vdAgentClipboardUTF8Text, "")
	}
	err := c.flushAgentLocked()
	c.agentMu.Unlock()
	if err != nil {
		c.finish(err)
	}
}

// SetClipboardText offers local text to the guest clipboard.
func (c *Client) SetClipboardText(text string) error {
	c.agentMu.Lock()
	if !c.sharing {
		c.agentMu.Unlock()
		return nil
	}
	c.clearFilesLocked()
	if !c.agentConnected || !c.hasAgentCap(vdAgentCapClipboardByDemand) {
		// No agent to hand it to; keep it so the next request is served once
		// the agent appears.
		c.localClipboard, c.hasLocal = text, true
		c.agentMu.Unlock()
		return nil
	}
	c.localClipboard, c.hasLocal = text, true
	c.queueClipboardLocked(vdAgentClipboardGrab, vdAgentClipboardUTF8Text, "")
	err := c.flushAgentLocked()
	c.agentMu.Unlock()
	if err != nil {
		return err
	}
	return nil
}

// TakeRemoteClipboard returns the remote text that arrived since the previous
// call, if any.
func (c *Client) TakeRemoteClipboard() (string, bool) {
	c.agentMu.Lock()
	defer c.agentMu.Unlock()
	text, ok := c.remoteClipboard, c.hasRemote
	c.remoteClipboard, c.hasRemote = "", false
	return text, ok
}

// AgentConnected reports whether the guest agent is connected.
func (c *Client) AgentConnected() bool {
	c.agentMu.Lock()
	defer c.agentMu.Unlock()
	return c.agentConnected
}

// CanResize reports whether the guest agent accepts monitor configuration.
func (c *Client) CanResize() bool {
	c.agentMu.Lock()
	defer c.agentMu.Unlock()
	return c.agentConnected && c.hasAgentCap(vdAgentCapMonitorsConfig)
}

// Resize asks the guest agent to resize the desktop to width x height.
func (c *Client) Resize(width, height int) error {
	if width <= 0 || height <= 0 || width > 16384 || height > 16384 {
		return fmt.Errorf("spice: invalid display size %dx%d", width, height)
	}
	c.agentMu.Lock()
	if !c.agentConnected || !c.hasAgentCap(vdAgentCapMonitorsConfig) {
		c.agentMu.Unlock()
		return errors.New("spice: display resize needs the guest agent")
	}
	var payload [28]byte
	binary.LittleEndian.PutUint32(payload[0:4], 1) // one monitor
	binary.LittleEndian.PutUint32(payload[4:8], vdAgentMonitorsFlagUsePos)
	binary.LittleEndian.PutUint32(payload[8:12], uint32(height))
	binary.LittleEndian.PutUint32(payload[12:16], uint32(width))
	binary.LittleEndian.PutUint32(payload[16:20], 32) // depth
	binary.LittleEndian.PutUint32(payload[20:24], 0)  // x
	binary.LittleEndian.PutUint32(payload[24:28], 0)  // y
	c.queueAgentMessageLocked(vdAgentMonitorsConfig, payload[:])
	err := c.flushAgentLocked()
	c.agentMu.Unlock()
	return err
}

func (c *Client) hasAgentCap(bit int) bool {
	return c.agentCapsReady && capBit(c.agentCaps, bit)
}

func (c *Client) agentStart(tokens uint32, replaceTokens bool) error {
	c.agentMu.Lock()
	c.clearFilesLocked()
	c.failTransferLocked(ErrTransferUnavailable)
	c.agentConnected = true
	c.agentCapsReady = false
	c.agentCaps = nil
	c.agentRecv = c.agentRecv[:0]
	if replaceTokens {
		c.agentTokens = int(tokens)
	}
	// Grant the server unlimited tokens for agent-to-client data.
	var start [4]byte
	binary.LittleEndian.PutUint32(start[:], ^uint32(0))
	err := c.main.cc.writeFrame(msgcMainAgentStart, start[:])
	if err == nil {
		c.queueAnnounceCapsLocked()
		err = c.flushAgentLocked()
	}
	c.agentMu.Unlock()
	if err == nil {
		c.notify()
	}
	return err
}

func (c *Client) agentStop() {
	c.agentMu.Lock()
	c.clearFilesLocked()
	c.failTransferLocked(ErrTransferUnavailable)
	c.agentConnected = false
	c.agentCapsReady = false
	c.agentCaps = nil
	c.agentRecv = c.agentRecv[:0]
	c.agentQueue = nil
	c.remoteClipboard, c.hasRemote = "", false
	c.agentMu.Unlock()
	c.notify()
}

func (c *Client) queueAnnounceCapsLocked() {
	request := uint32(0)
	if !c.agentCapsReady {
		request = 1
	}
	payload := make([]byte, 4+4*agentCapsWords)
	binary.LittleEndian.PutUint32(payload[0:4], request)
	words := capWords(
		vdAgentCapMonitorsConfig,
		vdAgentCapReply,
		vdAgentCapClipboardByDemand,
		vdAgentCapClipboardSelection,
		vdAgentCapMonitorsPosition,
		capFileDetails,
	)
	copy(payload[4:], wordsToBytes(words, agentCapsWords))
	c.queueAgentMessageLocked(vdAgentAnnounceCaps, payload)
}

func wordsToBytes(words []uint32, count int) []byte {
	out := make([]byte, count*4)
	for i := 0; i < count && i < len(words); i++ {
		binary.LittleEndian.PutUint32(out[i*4:i*4+4], words[i])
	}
	return out
}

// queueAgentMessageLocked splits a vdagent message into MSGC_MAIN_AGENT_DATA
// chunks of at most VD_AGENT_MAX_DATA_SIZE bytes. The first chunk includes
// the 20-byte VDAgentMessage header. Each chunk consumes one agent token.
func (c *Client) queueAgentMessageLocked(typ uint32, payload []byte) {
	if len(payload) > maxAgentMessage {
		return
	}
	var all []byte
	head := make([]byte, agentHeaderSize)
	binary.LittleEndian.PutUint32(head[0:4], vdAgentProtocol)
	binary.LittleEndian.PutUint32(head[4:8], typ)
	binary.LittleEndian.PutUint32(head[16:20], uint32(len(payload)))
	all = append(all, head...)
	all = append(all, payload...)
	first := true
	for len(all) > 0 {
		n := min(len(all), vdAgentMaxDataSize)
		if first {
			// The first chunk already contains the header; keep its total at
			// most VD_AGENT_MAX_DATA_SIZE, which it is.
			first = false
		}
		chunk := append([]byte(nil), all[:n]...)
		c.agentQueue = append(c.agentQueue, chunk)
		all = all[n:]
	}
}

func (c *Client) flushAgentLocked() error {
	for c.agentTokens > 0 {
		var grab *fileClipboard
		if len(c.agentQueue) == 0 {
			// Don't press Ctrl+V until the grab reaches the wire. An unsent
			// grab remains cancellable even while a drop is using the tokens.
			grab = c.files
			if grab == nil || grab.sent || grab.ctx.Err() != nil {
				break
			}
			c.queueClipboardLocked(vdAgentClipboardGrab, clipboardFileList, "")
		}
		chunk := c.agentQueue[0]
		c.agentQueue = c.agentQueue[1:]
		c.agentTokens--
		if err := c.main.cc.writeFrame(msgcMainAgentData, chunk); err != nil {
			return err
		}
		if grab != nil {
			grab.sent = true
			close(grab.ready)
		}
	}
	return nil
}

// The optional four-byte selection prefix is zero for the system clipboard.
func (c *Client) queueClipboardLocked(typ, format uint32, content string) {
	offset := 0
	if c.hasAgentCap(vdAgentCapClipboardSelection) {
		offset = 4
	}
	payload := make([]byte, offset+4+len(content))
	binary.LittleEndian.PutUint32(payload[offset:], format)
	copy(payload[offset+4:], content)
	c.queueAgentMessageLocked(typ, payload)
}

// agentData handles SPICE_MSG_MAIN_AGENT_DATA: chunks of VDAgentMessage that
// may split one message across several SPICE messages or carry several.
func (c *Client) agentData(data []byte) error {
	c.agentMu.Lock()
	c.agentRecv = append(c.agentRecv, data...)
	if len(c.agentRecv) > maxAgentMessage+agentHeaderSize {
		c.agentRecv = c.agentRecv[:0]
		c.agentMu.Unlock()
		return protocolError("agent message is too large")
	}
	var notify bool
	var err error
	for len(c.agentRecv) >= agentHeaderSize {
		protocol := binary.LittleEndian.Uint32(c.agentRecv[0:4])
		typ := binary.LittleEndian.Uint32(c.agentRecv[4:8])
		size := binary.LittleEndian.Uint32(c.agentRecv[16:20])
		if protocol != vdAgentProtocol {
			c.agentRecv = c.agentRecv[:0]
			err = protocolError("agent protocol %d is not supported", protocol)
			break
		}
		if size > maxAgentMessage {
			c.agentRecv = c.agentRecv[:0]
			err = protocolError("agent message type %d is too large", typ)
			break
		}
		if uint64(len(c.agentRecv)) < uint64(agentHeaderSize)+uint64(size) {
			break
		}
		payload := append([]byte(nil), c.agentRecv[agentHeaderSize:agentHeaderSize+int(size)]...)
		c.agentRecv = c.agentRecv[agentHeaderSize+int(size):]
		if len(c.agentRecv) == 0 {
			c.agentRecv = c.agentRecv[:0]
		} else {
			remaining := append([]byte(nil), c.agentRecv...)
			c.agentRecv = remaining
		}
		if err = c.handleAgentMessageLocked(typ, payload); err != nil {
			break
		}
		notify = true
	}
	flushErr := c.flushAgentLocked()
	c.agentMu.Unlock()
	if err == nil {
		err = flushErr
	}
	if notify {
		c.notify()
	}
	return err
}

func (c *Client) handleAgentMessageLocked(typ uint32, payload []byte) error {
	switch typ {
	case agentFileStatus:
		c.fileStatusLocked(payload)
	case vdAgentAnnounceCaps:
		if len(payload) < 4 {
			return nil
		}
		request := binary.LittleEndian.Uint32(payload[0:4])
		words := (len(payload) - 4) / 4
		if words > 64 {
			words = 64
		}
		caps := make([]uint32, words)
		for i := 0; i < words; i++ {
			caps[i] = binary.LittleEndian.Uint32(payload[4+4*i : 8+4*i])
		}
		c.agentCaps = caps
		c.agentCapsReady = true
		if c.hasAgentCap(capFileDisabled) {
			c.cancelTransferLocked()
		}
		if !c.hasAgentCap(vdAgentCapClipboardByDemand) {
			c.clearFilesLocked()
		}
		if request != 0 {
			c.queueAnnounceCapsLocked()
		}
		return nil
	case vdAgentClipboardGrab:
		body := payload
		if c.hasAgentCap(vdAgentCapClipboardSelection) {
			if len(body) < 4 {
				return nil
			}
			if body[0] != vdAgentSelectionClipboard {
				return nil
			}
			body = body[4:]
		}
		c.clearFilesLocked()
		hasUTF8 := false
		for i := 0; i+4 <= len(body); i += 4 {
			if binary.LittleEndian.Uint32(body[i:i+4]) == vdAgentClipboardUTF8Text {
				hasUTF8 = true
				break
			}
		}
		if !hasUTF8 || !c.sharing || !c.hasAgentCap(vdAgentCapClipboardByDemand) {
			return nil
		}
		c.queueClipboardLocked(vdAgentClipboardReq, vdAgentClipboardUTF8Text, "")
		return nil
	case vdAgentClipboardReq:
		body := payload
		if c.hasAgentCap(vdAgentCapClipboardSelection) {
			if len(body) < 4 {
				return nil
			}
			if body[0] != vdAgentSelectionClipboard {
				return nil
			}
			body = body[4:]
		}
		if len(body) < 4 || !c.sharing {
			return nil
		}
		switch binary.LittleEndian.Uint32(body) {
		case clipboardFileList:
			if f := c.files; f != nil && f.sent && f.ctx.Err() == nil {
				if len(c.agentQueue) > 0 && f.requested {
					return nil
				}
				f.requested = true
				c.queueClipboardLocked(vdAgentClipboard, clipboardFileList, f.list)
			} else {
				c.queueClipboardLocked(vdAgentClipboard, vdAgentClipboardNone, "")
			}
		case vdAgentClipboardUTF8Text:
			if c.hasLocal {
				c.queueClipboardLocked(vdAgentClipboard, vdAgentClipboardUTF8Text, c.localClipboard)
			}
		}
		return nil
	case vdAgentClipboard:
		body := payload
		if c.hasAgentCap(vdAgentCapClipboardSelection) {
			if len(body) < 4 {
				return nil
			}
			if body[0] != vdAgentSelectionClipboard {
				return nil
			}
			body = body[4:]
		}
		if len(body) < 4 || binary.LittleEndian.Uint32(body[0:4]) != vdAgentClipboardUTF8Text {
			return nil
		}
		if !c.sharing {
			return nil
		}
		text := string(body[4:])
		if !utf8.ValidString(text) {
			return nil
		}
		// Drop NULs some agents leave at the end.
		text = strings.TrimRight(text, "\x00")
		c.clearFilesLocked()
		c.remoteClipboard, c.hasRemote = text, true
		return nil
	case vdAgentClipboardRel:
		body := payload
		if c.hasAgentCap(vdAgentCapClipboardSelection) {
			if len(body) < 4 || body[0] != vdAgentSelectionClipboard {
				return nil
			}
		}
		if c.sharing {
			c.remoteClipboard, c.hasRemote = "", false
		}
		return nil
	}
	// Other agent messages (reply, display config, max clipboard, ...) are
	// informational; ignore them.
	return nil
}

// mainChannel holds the main channel's state and message handler.

type channelID struct {
	kind byte
	id   byte
}

type mainInit struct {
	sessionID           uint32
	displayChannelsHint uint32
	supportedMouseModes uint32
	currentMouseMode    uint32
	agentConnected      uint32
	agentTokens         uint32
	multiMediaTime      uint32
	ramHint             uint32
}

type mainChannel struct {
	client     *Client
	cc         *channelConn
	initCh     chan mainInit
	channelsCh chan []channelID
}

func (m *mainChannel) handle(typ uint16, data []byte) error {
	switch typ {
	case msgMainInit:
		if len(data) < 32 {
			return protocolError("short MAIN_INIT")
		}
		var init mainInit
		init.sessionID = binary.LittleEndian.Uint32(data[0:4])
		init.displayChannelsHint = binary.LittleEndian.Uint32(data[4:8])
		init.supportedMouseModes = binary.LittleEndian.Uint32(data[8:12])
		init.currentMouseMode = binary.LittleEndian.Uint32(data[12:16])
		init.agentConnected = binary.LittleEndian.Uint32(data[16:20])
		init.agentTokens = binary.LittleEndian.Uint32(data[20:24])
		init.multiMediaTime = binary.LittleEndian.Uint32(data[24:28])
		init.ramHint = binary.LittleEndian.Uint32(data[28:32])
		m.client.setMouseMode(init.supportedMouseModes, init.currentMouseMode)
		select {
		case m.initCh <- init:
		default:
		}
		if init.agentConnected != 0 {
			return m.client.agentStart(init.agentTokens, true)
		}
	case msgMainChannelsList:
		if len(data) < 4 {
			return protocolError("short CHANNELS_LIST")
		}
		count := int(binary.LittleEndian.Uint32(data[0:4]))
		if count < 0 || 4+2*count > len(data) {
			return protocolError("bad channel count %d", count)
		}
		list := make([]channelID, 0, count)
		for i := 0; i < count; i++ {
			list = append(list, channelID{data[4+2*i], data[5+2*i]})
		}
		select {
		case m.channelsCh <- list:
		default:
		}
	case msgMainMouseMode:
		if len(data) < 4 {
			return nil
		}
		supported := uint32(binary.LittleEndian.Uint16(data[0:2]))
		current := uint32(binary.LittleEndian.Uint16(data[2:4]))
		m.client.setMouseMode(supported, current)
	case msgMainMultiMediaTime:
		// Informational.
	case msgMainAgentConnected:
		return m.client.agentStart(0, false)
	case msgMainAgentConnectedTokens:
		if len(data) < 4 {
			return nil
		}
		tokens := binary.LittleEndian.Uint32(data[0:4])
		return m.client.agentStart(tokens, true)
	case msgMainAgentDisconn:
		m.client.agentStop()
	case msgMainAgentToken:
		if len(data) < 4 {
			return nil
		}
		tokens := int(binary.LittleEndian.Uint32(data[0:4]))
		c := m.client
		c.agentMu.Lock()
		c.agentTokens += tokens
		err := c.flushAgentLocked()
		if c.transfer != nil && c.agentTokens > 0 {
			c.transfer.signal()
		}
		c.agentMu.Unlock()
		return err
	case msgMainAgentData:
		return m.client.agentData(data)
	case msgMainName:
		if len(data) < 4 {
			return nil
		}
		n := int(binary.LittleEndian.Uint32(data[0:4]))
		if n < 0 || 4+n > len(data) {
			return nil
		}
		name := string(data[4 : 4+n])
		name = strings.TrimRight(name, "\x00")
		m.client.mu.Lock()
		m.client.serverName = name
		m.client.mu.Unlock()
	case msgMainUUID:
		// The UUID is not shown anywhere.
	case msgMainMigrateBegin, 102:
		return protocolError("server migration is not supported")
	}
	return nil
}
