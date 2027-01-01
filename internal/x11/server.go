package x11

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"time"
)

const maxRequestWords = 1 << 20 // 4 MiB

// EventKind names a change in a top-level X window that Motty shows.
type EventKind uint8

const (
	EventMapped EventKind = iota + 1
	EventUnmapped
	EventUpdated
	EventDestroyed
	// EventClipboard reports that an X client put text on the clipboard and
	// the built-in server has fetched it; RemoteClipboard returns it.
	EventClipboard
	// EventMoveResize reports that an X client asked the window manager to move
	// or resize its top-level window with the pointer (_NET_WM_MOVERESIZE).
	// Direction is MoveResizeMove to move, or 0 through 7 to resize from the
	// edges clockwise from the top left.
	EventMoveResize
)

// MoveResizeMove is Event.Direction for a move; 0 through 7 resize from the
// eight edges clockwise from the top left, as _NET_WM_MOVERESIZE numbers them.
const MoveResizeMove uint8 = 8

// Event reports a change of a top-level window.
type Event struct {
	Kind      EventKind
	Window    uint32
	Direction uint8
}

// Presenter receives a window's picture, matching the picture half of the
// workbench's desktop presenter. Pixels are BGRA with tight rows, or stride
// bytes between rows.
type Presenter interface {
	Resize(width, height int)
	Update(x, y, width, height int, pix []byte, stride int)
}

// Options configure a Server.
type Options struct {
	// Width and Height are the virtual screen size in pixels; zero gives
	// 1920x1080. Rootless windows keep their own sizes; the screen is only
	// reported to clients in the connection setup.
	Width, Height int
	// ScreenWidthMM and ScreenHeightMM are the screen's physical size.
	ScreenWidthMM, ScreenHeightMM int
	// Notify receives window lifecycle and picture changes. It is called from
	// a goroutine owned by the server, in order.
	Notify func(Event)
}

const (
	rootWindowID = 0x100
	rootVisualID = 0x21
	// defaultColormapID is the root window's TrueColor colormap.
	defaultColormapID = 0x20
	// defaultDepth is the depth of the default screen; the 32-bit ARGB
	// visual is offered beside it as visual 0x22.
	defaultDepth = 24
)

// Server is an in-process X11 display server. It is safe for concurrent use.
type Server struct {
	mu                sync.Mutex
	opts              Options
	width, height     int
	widthMM, heightMM int

	clients      map[*client]bool
	nextFrameID  uint32
	nextClientID uint32
	nextTime     uint32
	startTime    time.Time

	windows   map[uint32]*window
	pixmaps   map[uint32]*pixmap
	gcs       map[uint32]*gc
	fonts     map[uint32]*font
	pictures  map[uint32]*picture
	glyphSets map[uint32]*glyphSet
	cursors   map[uint32]*cursor
	colormaps map[uint32]*colormap

	atoms     []string
	atomNames map[string]uint32

	root  *window
	focus uint32
	// pointer is the last pointer position in root coordinates.
	pointerX, pointerY int
	// pointerButtons is the button state delivered to clients; pointerWindow
	// is the child of root under the pointer, if any.
	pointerWindow   uint32
	pointerChild    uint32
	pointerState    uint16
	pointerButtons  uint8
	pointerButtonsX uint16
	activeTop       uint32
	pointerTop      uint32
	pointerTopX     int
	pointerTopY     int
	// pointerWin is the deepest window the pointer is in; the root window
	// when it is not inside a presented top-level window. It drives
	// LeaveNotify/EnterNotify events as the pointer moves or windows change.
	pointerWin      *window
	pointerGrab     *pointerGrab
	lastPointerGrab uint32
	modHeld         map[uint16]int
	// pointerMap maps each physical button to the logical button reported
	// to clients (SetPointerMapping); zero disables the button.
	pointerMap     [pointerButtonCount]byte
	pointerControl pointerControl
	screenSaver    screenSaverSettings
	fontPath       []string
	keyDown        [256]bool
	// keymap is the core keyboard mapping: keycode -> two keysyms.
	keymap     [256][2]uint32
	modMap     [8][]byte
	keyState   uint16
	lockKeys   uint16
	scratchKey byte
	dirtyKeys  []byte

	atomWMS0                   uint32
	atomNetSupported           uint32
	atomNetSupportingWMCheck   uint32
	atomNetWMName              uint32
	atomNetWMState             uint32
	atomNetWMStateMaxHorz      uint32
	atomNetWMStateMaxVert      uint32
	atomNetFrameExtents        uint32
	atomNetRequestFrameExtents uint32
	atomNetWMMoveResize        uint32
	atomMotifWMHints           uint32
	selectionOwner             map[uint32]selectionOwner
	// localClipboard is the text offered by this computer; when set it owns
	// CLIPBOARD until an X client takes it. pendingSelections maps an
	// in-flight transfer to its requestor's selection request.
	localClipboard     string
	atomClipboard      uint32
	atomUTF8           uint32
	atomTargets        uint32
	atomText           uint32
	atomMottySel       uint32
	atomDelete         uint32
	remoteClipboard    string
	hasRemoteClipboard bool

	extensions   []extension
	extByMajor   map[byte]int
	extByName    map[string]byte
	nextExtMajor byte
	nextExtEvent byte
	nextExtError byte

	xkbClients   map[*client]*xkbClient
	xkbEventBase byte
	xkbErrorBase byte
	xkbMajor     byte

	notify    chan Event
	closed    chan struct{}
	closeOnce sync.Once

	// Frame-atomic presentation. Drawing requests accumulate damage in a
	// top-level window's outDirty list; commitLoop flattens it into the
	// window's output surface once the drawing client pauses, and only then
	// does the presenter hear about it. A burst of requests that paints one
	// toolkit frame therefore reaches the screen whole instead of being
	// sampled between requests.
	dirtyTops      map[*window]struct{}
	commitWake     chan struct{}
	commitQuiet    time.Duration
	commitMaxDelay time.Duration
	inRequest      bool
	requestTouched []*window
}

type selectionOwner struct {
	client *client
	window uint32
	time   uint32
}

// NewServer returns an empty rootless X server.
func NewServer(opts Options) *Server {
	if opts.Width <= 0 {
		opts.Width = 1920
	}
	if opts.Height <= 0 {
		opts.Height = 1080
	}
	if opts.ScreenWidthMM <= 0 {
		opts.ScreenWidthMM = opts.Width * 25 / 96
	}
	if opts.ScreenHeightMM <= 0 {
		opts.ScreenHeightMM = opts.Height * 25 / 96
	}
	s := &Server{
		opts: opts, width: opts.Width, height: opts.Height,
		widthMM: opts.ScreenWidthMM, heightMM: opts.ScreenHeightMM,
		startTime:      time.Now(),
		clients:        make(map[*client]bool),
		windows:        make(map[uint32]*window),
		pixmaps:        make(map[uint32]*pixmap),
		gcs:            make(map[uint32]*gc),
		fonts:          make(map[uint32]*font),
		pictures:       make(map[uint32]*picture),
		glyphSets:      make(map[uint32]*glyphSet),
		cursors:        make(map[uint32]*cursor),
		colormaps:      make(map[uint32]*colormap),
		atomNames:      make(map[string]uint32),
		focus:          focusPointerRoot,
		selectionOwner: make(map[uint32]selectionOwner),
		modHeld:        make(map[uint16]int),
		extByMajor:     make(map[byte]int),
		extByName:      make(map[string]byte),
		nextExtMajor:   128, nextExtEvent: 100, nextExtError: 80,
		nextFrameID:    0x200,
		notify:         make(chan Event, 256),
		closed:         make(chan struct{}),
		dirtyTops:      make(map[*window]struct{}),
		commitWake:     make(chan struct{}, 1),
		commitQuiet:    defaultCommitQuiet,
		commitMaxDelay: defaultCommitMaxDelay,
	}
	for index, name := range predefinedAtoms {
		id := uint32(index + 1)
		s.atoms = append(s.atoms, name)
		s.atomNames[name] = id
	}
	s.initKeymap()
	s.registerExtensions()
	s.root = s.newRootWindow()
	s.initWindowManagerLocked()
	s.initXKBKeyboardLocked()
	s.resetPointer()
	s.resetDeviceSettings()
	go s.commitLoop()
	go s.notifyLoop()
	return s
}

func (s *Server) notifyLoop() {
	for {
		select {
		case event := <-s.notify:
			if s.opts.Notify != nil {
				s.opts.Notify(event)
			}
		case <-s.closed:
			return
		}
	}
}

func (s *Server) emitLocked(event Event) {
	select {
	case s.notify <- event:
	case <-s.closed:
	}
}

func (s *Server) emit(event Event) {
	s.mu.Lock()
	s.emitLocked(event)
	s.mu.Unlock()
}

// Close stops all clients and the notification goroutine.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.mu.Lock()
		clients := make([]*client, 0, len(s.clients))
		for c := range s.clients {
			clients = append(clients, c)
		}
		s.mu.Unlock()
		for _, c := range clients {
			c.disconnect()
		}
	})
}

// Serve runs one X11 client connection whose setup packet has already been
// read and validated by the forwarding layer. It blocks until the connection
// ends.
func (s *Server) Serve(setupBytes []byte, conn io.ReadWriteCloser) error {
	setup, err := parseSetupBytes(setupBytes)
	if err != nil {
		conn.Close()
		return err
	}
	if setup.Major != 11 {
		writeFailedHandshake(conn, setup.Order, "unsupported protocol version")
		conn.Close()
		return errors.New("x11: unsupported client protocol version")
	}
	c := &client{
		server: s,
		order:  setup.Order,
		rw:     conn,
		out:    make(chan []byte, 1024),
		done:   make(chan struct{}),
	}
	s.mu.Lock()
	s.nextClientID++
	if s.nextClientID == 0 {
		s.nextClientID = 1
	}
	c.id = s.nextClientID
	c.resourceBase = 0x02000000 * (c.id%0x80 + 1)
	if c.resourceBase == 0 {
		c.resourceBase = 0x02000000
	}
	c.resourceMask = 0x01ffffff
	s.clients[c] = true
	success := s.setupSuccessLocked(c, setup)
	s.mu.Unlock()

	go c.writeLoop()
	c.send(success)
	err = c.readLoop()
	s.mu.Lock()
	delete(s.clients, c)
	s.destroyClientResourcesLocked(c)
	s.mu.Unlock()
	c.disconnect()
	conn.Close()
	return err
}

// ServeConn serves one already-accepted X11 client connection, reading its
// setup packet itself. Serve is what the SSH forwarding layer calls with the
// setup it has already read and validated.
func (s *Server) ServeConn(conn io.ReadWriteCloser) error {
	header := make([]byte, 12)
	if _, err := io.ReadFull(conn, header); err != nil {
		conn.Close()
		return err
	}
	var order binary.ByteOrder = binary.BigEndian
	if header[0] == 'l' {
		order = binary.LittleEndian
	} else if header[0] != 'B' {
		conn.Close()
		return errors.New("x11: bad byte order in setup")
	}
	nameLen := int(order.Uint16(header[6:]))
	dataLen := int(order.Uint16(header[8:]))
	if nameLen > 4096 || dataLen > 65536 {
		conn.Close()
		return errors.New("x11: malformed setup")
	}
	rest := make([]byte, pad4(nameLen)+pad4(dataLen))
	if _, err := io.ReadFull(conn, rest); err != nil {
		conn.Close()
		return err
	}
	setup := make([]byte, 0, len(header)+len(rest))
	setup = append(setup, header...)
	setup = append(setup, rest...)
	return s.Serve(setup, conn)
}

// parseSetupBytes parses a raw connection setup packet.
func parseSetupBytes(data []byte) (setup, error) {
	var out setup
	if len(data) < 12 {
		return out, errors.New("x11: short setup packet")
	}
	out.Order = binary.BigEndian
	if data[0] == 'l' {
		out.Order = binary.LittleEndian
	} else if data[0] != 'B' {
		return out, errors.New("x11: bad byte order in setup")
	}
	out.Major = out.Order.Uint16(data[2:])
	out.Minor = out.Order.Uint16(data[4:])
	nameLen := int(out.Order.Uint16(data[6:]))
	dataLen := int(out.Order.Uint16(data[8:]))
	if nameLen > 4096 || dataLen > 65536 || len(data) < 12+pad4(nameLen)+pad4(dataLen) {
		return out, errors.New("x11: malformed setup packet")
	}
	out.AuthName = string(data[12 : 12+nameLen])
	out.AuthData = data[12+pad4(nameLen) : 12+pad4(nameLen)+dataLen]
	return out, nil
}

type setup struct {
	Order        binary.ByteOrder
	Major, Minor uint16
	AuthName     string
	AuthData     []byte
}

func writeFailedHandshake(w io.Writer, order binary.ByteOrder, reason string) {
	if len(reason) > 255 {
		reason = reason[:255]
	}
	data := make([]byte, 8+pad4(len(reason)))
	data[0] = 0
	data[1] = byte(len(reason))
	order.PutUint16(data[2:], 11)
	order.PutUint16(data[4:], 0)
	order.PutUint16(data[6:], uint16(pad4(len(reason))/4))
	copy(data[8:], reason)
	_, _ = w.Write(data)
}

// setupSuccessLocked builds the success reply to a connection setup.
func (s *Server) setupSuccessLocked(c *client, setup setup) []byte {
	order := c.order
	body := make([]byte, 0, 256)
	put32 := func(v uint32) { var b [4]byte; order.PutUint32(b[:], v); body = append(body, b[:]...) }
	put16 := func(v uint16) { var b [2]byte; order.PutUint16(b[:], v); body = append(body, b[:]...) }

	// xConnSetup (32 bytes).
	put32(0)              // release
	put32(c.resourceBase) // resource-id-base
	put32(c.resourceMask) // resource-id-mask
	put32(0)              // motion buffer size
	vendor := "Motty"
	put16(uint16(len(vendor)))
	put16(65535)              // maximum request length in 4-byte units
	body = append(body, 1, 6) // numRoots, numFormats
	// imageByteOrder LSBFirst, bitmapBitOrder LeastSignificant, unit 32, pad 32
	body = append(body, 0, 0, 32, 32)
	body = append(body, 8, 255) // minKeyCode, maxKeyCode
	put32(0)                    // pad2
	body = append(body, vendor...)
	for len(body)%4 != 0 {
		body = append(body, 0)
	}
	// xPixmapFormat (8 bytes each): depth, bitsPerPixel, scanlinePad, pad1, pad2.
	formats := []struct{ depth, bpp, pad byte }{
		{1, 1, 8}, {4, 4, 8}, {8, 8, 8}, {16, 16, 8}, {24, 32, 32}, {32, 32, 32},
	}
	for _, f := range formats {
		body = append(body, f.depth, f.bpp, f.pad, 0, 0, 0, 0, 0)
	}
	// xWindowRoot (40 bytes).
	put32(rootWindowID)
	put32(defaultColormapID)
	put32(0xffffff) // white pixel
	put32(0)        // black pixel
	put32(0)        // current input mask
	put16(uint16(s.width))
	put16(uint16(s.height))
	put16(uint16(s.widthMM))
	put16(uint16(s.heightMM))
	put16(1) // min installed maps
	put16(1) // max installed maps
	put32(rootVisualID)
	body = append(body, 0, 0, defaultDepth, 2) // backing store, save unders, root depth, nDepths
	writeVisual := func(id uint32) {
		put32(id)
		body = append(body, 4, 8) // TrueColor, 8 bits per RGB value
		put16(256)                // colormap entries
		put32(0xff0000)
		put32(0x00ff00)
		put32(0x0000ff)
		put32(0) // pad
	}
	// depth 24
	body = append(body, 24, 0)
	put16(1)
	put32(0)
	writeVisual(rootVisualID)
	// depth 32
	body = append(body, 32, 0)
	put16(1)
	put32(0)
	writeVisual(0x22)

	prefix := make([]byte, 8)
	prefix[0] = 1
	order.PutUint16(prefix[2:], 11)
	order.PutUint16(prefix[4:], 0)
	out := make([]byte, 8+len(body))
	copy(out, prefix)
	copy(out[8:], body)
	order.PutUint16(out[6:], uint16(len(body)/4))
	return out
}

// client is one connected X11 client.
type client struct {
	server      *Server
	id          uint32
	order       binary.ByteOrder
	rw          io.ReadWriteCloser
	dataByte    byte
	secondByte  byte
	majorOpcode byte
	out         chan []byte
	done        chan struct{}
	once        sync.Once

	resourceBase uint32
	resourceMask uint32
	seq          uint16
	// closed is guarded by the server mutex.
	closed bool
}

func (c *client) disconnect() {
	c.once.Do(func() {
		close(c.done)
		_ = c.rw.Close()
	})
}

func (c *client) isClosed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *client) send(packet []byte) {
	if packet == nil {
		return
	}
	select {
	case <-c.done:
		return
	default:
	}
	select {
	case c.out <- packet:
	case <-c.done:
	default:
		// A client that stops reading is disconnected rather than allowed to
		// grow the queue without bound.
		c.disconnect()
	}
}

func (c *client) writeLoop() {
	for {
		select {
		case packet := <-c.out:
			if _, err := c.rw.Write(packet); err != nil {
				c.disconnect()
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *client) readLoop() error {
	header := make([]byte, 4)
	for {
		if _, err := io.ReadFull(c.rw, header); err != nil {
			return err
		}
		length := int(c.order.Uint16(header[2:]))
		var body []byte
		if length == 0 {
			extra := make([]byte, 4)
			if _, err := io.ReadFull(c.rw, extra); err != nil {
				return err
			}
			totalWords := int(c.order.Uint32(extra))
			if totalWords < 2 || totalWords > maxRequestWords {
				return errors.New("x11: bad large request length")
			}
			rest := make([]byte, totalWords*4-8)
			if _, err := io.ReadFull(c.rw, rest); err != nil {
				return err
			}
			// Drop the extended length word so request payloads always start
			// at offset 4, like an ordinary request.
			body = make([]byte, 0, len(header)+len(rest))
			body = append(body, header...)
			body = append(body, rest...)
		} else {
			if length < 1 || length > maxRequestWords {
				return errors.New("x11: bad request length")
			}
			rest := make([]byte, length*4-4)
			if _, err := io.ReadFull(c.rw, rest); err != nil {
				return err
			}
			body = make([]byte, 0, length*4)
			body = append(body, header...)
			body = append(body, rest...)
		}
		if err := c.server.handleRequest(c, body); err != nil {
			return err
		}
	}
}

func (s *Server) nextSeq(c *client) uint16 {
	c.seq++
	return c.seq
}

// handleRequest dispatches one request held in data (header included).
func (s *Server) handleRequest(c *client, data []byte) (err error) {
	if len(data) < 4 {
		return errors.New("x11: short request")
	}
	opcode := data[0]
	s.mu.Lock()
	defer func() {
		s.finishRequestLocked()
		s.mu.Unlock()
		if recovered := recover(); recovered != nil {
			err = errors.New("x11: request handler panic")
		}
	}()
	s.inRequest = true
	s.requestTouched = s.requestTouched[:0]
	seq := s.nextSeq(c)
	c.seq = seq
	c.dataByte = data[1]
	c.secondByte = data[1]
	c.majorOpcode = opcode
	r := &requestReader{data: data, order: c.order, dataByte: data[1]}
	r.pos = 4
	handler := s.dispatch(opcode)
	if handler == nil {
		if idx, ok := s.extByMajor[opcode]; ok {
			s.extensions[idx].handle(s, c, seq, r)
			return nil
		}
		s.sendErrorLocked(c, seq, errBadRequest, 0, data[1], opcode)
		return nil
	}
	handler(s, c, seq, r)
	return nil
}

func (s *Server) sendErrorLocked(c *client, seq uint16, code byte, value uint32, minor, major byte) {
	if major == 0 {
		major = c.majorOpcode
		if major >= 128 {
			minor = c.secondByte
		} else {
			minor = 0
		}
	}
	buf := make([]byte, 32)
	buf[0] = 0
	buf[1] = code
	c.order.PutUint16(buf[2:], seq)
	c.order.PutUint32(buf[4:], value)
	c.order.PutUint16(buf[8:], uint16(minor))
	buf[10] = major
	c.send(buf)
}

func (s *Server) reply(c *client, seq uint16, w *replyWriter) {
	w.setSeq(seq)
	// The header length counts 4-byte units after the 32-byte reply header.
	w.order.PutUint32(w.buf[4:], uint32(len(w.buf)-32)/4)
	c.send(w.bytes())
}

func (s *Server) sendEvent(c *client, packet []byte) {
	if c == nil || c.closed {
		return
	}
	c.send(packet)
}

func (s *Server) nowLocked() uint32 {
	elapsed := time.Since(s.startTime)
	ms := uint32(elapsed / time.Millisecond)
	s.nextTime = ms
	return ms
}

func (c *client) owns(xid uint32) bool {
	if xid == rootWindowID {
		return false
	}
	return xid&^c.resourceMask == c.resourceBase && c.resourceMask != 0
}

func (s *Server) allocIDLocked(c *client, requested uint32) (uint32, bool) {
	if requested != 0 {
		if !c.owns(requested) {
			return 0, false
		}
		return requested, true
	}
	// Clients allocate their own IDs from their range; a zero ID is invalid.
	return 0, false
}

// destroyClientResourcesLocked releases everything a disconnected client owned.
func (s *Server) destroyClientResourcesLocked(c *client) {
	c.closed = true
	if s.pointerGrab != nil && s.pointerGrab.client == c {
		s.releasePointerLocked()
	}
	var windows []*window
	for _, w := range s.windows {
		if w.client == c {
			windows = append(windows, w)
		}
	}
	for _, w := range windows {
		s.destroyWindowLocked(c, w, false)
	}
	for id, p := range s.pixmaps {
		if p.client == c {
			delete(s.pixmaps, id)
		}
	}
	for id, g := range s.gcs {
		if g.client == c {
			delete(s.gcs, id)
		}
	}
	for id, f := range s.fonts {
		if f.client == c {
			delete(s.fonts, id)
		}
	}
	for id, p := range s.pictures {
		if p.client == c {
			delete(s.pictures, id)
		}
	}
	for id, g := range s.glyphSets {
		if g.client == c {
			delete(s.glyphSets, id)
		}
	}
	for id, cur := range s.cursors {
		if cur.client == c {
			delete(s.cursors, id)
		}
	}
	for id, cm := range s.colormaps {
		if cm.client == c {
			delete(s.colormaps, id)
		}
	}
	for atom, owner := range s.selectionOwner {
		if owner.client == c {
			delete(s.selectionOwner, atom)
			s.sendSelectionClearLocked(atom, owner)
		}
	}
	for _, w := range s.windows {
		delete(w.eventMasks, c)
	}
	delete(s.xkbClients, c)
}

func (s *Server) clientForWindowLocked(id uint32) *client {
	if w, ok := s.windows[id]; ok {
		return w.client
	}
	return nil
}

// dispatch returns the core request handler for opcode.
func (s *Server) dispatch(opcode byte) func(*Server, *client, uint16, *requestReader) {
	switch opcode {
	case opCreateWindow:
		return (*Server).createWindow
	case opChangeWindowAttributes:
		return (*Server).changeWindowAttributes
	case opGetWindowAttributes:
		return (*Server).getWindowAttributes
	case opDestroyWindow:
		return (*Server).destroyWindow
	case opDestroySubwindows:
		return (*Server).destroySubwindows
	case opReparentWindow:
		return (*Server).reparentWindow
	case opMapWindow:
		return (*Server).mapWindow
	case opMapSubwindows:
		return (*Server).mapSubwindows
	case opUnmapWindow:
		return (*Server).unmapWindow
	case opUnmapSubwindows:
		return (*Server).unmapSubwindows
	case opConfigureWindow:
		return (*Server).configureWindow
	case opCirculateWindow:
		return (*Server).circulateWindow
	case opGetGeometry:
		return (*Server).getGeometry
	case opQueryTree:
		return (*Server).queryTree
	case opInternAtom:
		return (*Server).internAtom
	case opGetAtomName:
		return (*Server).getAtomName
	case opChangeProperty:
		return (*Server).changeProperty
	case opDeleteProperty:
		return (*Server).deleteProperty
	case opGetProperty:
		return (*Server).getProperty
	case opListProperties:
		return (*Server).listProperties
	case opSetSelectionOwner:
		return (*Server).setSelectionOwner
	case opGetSelectionOwner:
		return (*Server).getSelectionOwner
	case opConvertSelection:
		return (*Server).convertSelection
	case opSendEvent:
		return (*Server).sendEventRequest
	case opGrabPointer:
		return (*Server).grabPointer
	case opUngrabPointer:
		return (*Server).ungrabPointer
	case opGrabButton, opUngrabButton:
		return (*Server).ignoreRequest
	case opChangeActivePointerGrab:
		return (*Server).changeActivePointerGrab
	case opGrabKeyboard:
		return (*Server).grabKeyboard
	case opUngrabKeyboard:
		return (*Server).ungrabKeyboard
	case opGrabKey, opUngrabKey:
		return (*Server).ignoreRequest
	case opAllowEvents:
		return (*Server).ignoreRequest
	case opGrabServer, opUngrabServer:
		return (*Server).ignoreRequest
	case opQueryPointer:
		return (*Server).queryPointer
	case opGetMotionEvents:
		return (*Server).getMotionEvents
	case opTranslateCoordinates:
		return (*Server).translateCoordinates
	case opWarpPointer:
		return (*Server).warpPointer
	case opSetInputFocus:
		return (*Server).setInputFocus
	case opGetInputFocus:
		return (*Server).getInputFocus
	case opQueryKeymap:
		return (*Server).queryKeymap
	case opOpenFont:
		return (*Server).openFont
	case opCloseFont:
		return (*Server).closeFont
	case opQueryFont:
		return (*Server).queryFont
	case opQueryTextExtents:
		return (*Server).queryTextExtents
	case opListFonts:
		return (*Server).listFonts
	case opListFontsWithInfo:
		return (*Server).listFontsWithInfo
	case opSetFontPath:
		return (*Server).setFontPath
	case opGetFontPath:
		return (*Server).getFontPath
	case opCreatePixmap:
		return (*Server).createPixmap
	case opFreePixmap:
		return (*Server).freePixmap
	case opCreateGC:
		return (*Server).createGC
	case opChangeGC:
		return (*Server).changeGC
	case opCopyGC:
		return (*Server).copyGC
	case opSetDashes:
		return (*Server).setDashes
	case opSetClipRectangles:
		return (*Server).setClipRectangles
	case opFreeGC:
		return (*Server).freeGC
	case opClearArea:
		return (*Server).clearArea
	case opCopyArea:
		return (*Server).copyArea
	case opCopyPlane:
		return (*Server).copyPlane
	case opPolyPoint:
		return (*Server).polyPoint
	case opPolyLine:
		return (*Server).polyLine
	case opPolySegment:
		return (*Server).polySegment
	case opPolyRectangle:
		return (*Server).polyRectangle
	case opPolyArc:
		return (*Server).polyArc
	case opFillPoly:
		return (*Server).fillPoly
	case opPolyFillRectangle:
		return (*Server).polyFillRectangle
	case opPolyFillArc:
		return (*Server).polyFillArc
	case opPutImage:
		return (*Server).putImage
	case opGetImage:
		return (*Server).getImage
	case opPolyText8:
		return (*Server).polyText8
	case opPolyText16:
		return (*Server).polyText16
	case opImageText8:
		return (*Server).imageText8
	case opImageText16:
		return (*Server).imageText16
	case opCreateColormap:
		return (*Server).createColormap
	case opFreeColormap:
		return (*Server).freeColormap
	case opCopyColormapAndFree, opInstallColormap, opUninstallColormap:
		return (*Server).ignoreRequest
	case opListInstalledColormaps:
		return (*Server).listInstalledColormaps
	case opAllocColor:
		return (*Server).allocColor
	case opAllocNamedColor:
		return (*Server).allocNamedColor
	case opAllocColorCells:
		return (*Server).allocColorCells
	case opAllocColorPlanes:
		return (*Server).allocColorPlanes
	case opFreeColors, opStoreColors, opStoreNamedColor:
		return (*Server).ignoreRequest
	case opQueryColors:
		return (*Server).queryColors
	case opLookupColor:
		return (*Server).lookupColor
	case opCreateCursor:
		return (*Server).createCursor
	case opCreateGlyphCursor:
		return (*Server).createGlyphCursor
	case opFreeCursor:
		return (*Server).freeCursor
	case opRecolorCursor:
		return (*Server).recolorCursor
	case opQueryBestSize:
		return (*Server).queryBestSize
	case opQueryExtension:
		return (*Server).queryExtension
	case opListExtensions:
		return (*Server).listExtensions
	case opChangeKeyboardMapping:
		return (*Server).changeKeyboardMapping
	case opGetKeyboardMapping:
		return (*Server).getKeyboardMapping
	case opChangeKeyboardControl:
		return (*Server).changeKeyboardControl
	case opGetKeyboardControl:
		return (*Server).getKeyboardControl
	case opBell:
		return (*Server).ignoreRequest
	case opChangePointerControl:
		return (*Server).changePointerControl
	case opGetPointerControl:
		return (*Server).getPointerControl
	case opSetScreenSaver:
		return (*Server).setScreenSaver
	case opGetScreenSaver:
		return (*Server).getScreenSaver
	case opListHosts:
		return (*Server).listHosts
	case opChangeHosts, opSetAccessControl, opSetCloseDownMode, opKillClient:
		return (*Server).ignoreRequest
	case opRotateProperties:
		return (*Server).rotateProperties
	case opSetPointerMapping:
		return (*Server).setPointerMapping
	case opGetPointerMapping:
		return (*Server).getPointerMapping
	case opForceScreenSaver:
		return (*Server).ignoreRequest
	case opSetModifierMapping:
		return (*Server).setModifierMapping
	case opGetModifierMapping:
		return (*Server).getModifierMapping
	case opNoOperation:
		return (*Server).ignoreRequest
	}
	return nil
}

func (s *Server) ignoreRequest(c *client, seq uint16, r *requestReader) {}

func (s *Server) ignoreRequestReply() {}
