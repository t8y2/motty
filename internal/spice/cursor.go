package spice

import (
	"encoding/binary"
	"sync"
)

// PointerKind describes what the server last said about its pointer.
type PointerKind uint8

const (
	// PointerNone means the server has not named a pointer shape yet.
	PointerNone PointerKind = iota
	// PointerHidden means the server hid its pointer.
	PointerHidden
	// PointerSystem means the server asks for the ordinary local pointer.
	PointerSystem
	// PointerBitmap means the server paints its pointer with PointerShape.
	PointerBitmap
)

// PointerShape is a server cursor converted to BGRA rows, top down, with the
// color not multiplied by alpha. Invert marks pixels that invert the picture
// behind them (a monochrome cursor with AND=1, XOR=1), where BGRA is left
// transparent.
type PointerShape struct {
	Width, Height int
	HotX, HotY    int
	BGRA          []byte
	Invert        []bool
}

const (
	maxCursorSide    = 1024
	maxCursorPixels  = maxCursorSide * maxCursorSide
	maxCursorCacheN  = 256
	cursorCacheBytes = 16 << 20
)

type cursorState struct {
	client *Client
	cc     *channelConn

	mu      sync.Mutex
	kind    PointerKind
	shape   PointerShape
	version int
	x, y    int
	visible bool
	cache   map[uint64]PointerShape
	cacheN  int
}

func newCursorState(client *Client, cc *channelConn) *cursorState {
	return &cursorState{client: client, cc: cc, cache: make(map[uint64]PointerShape)}
}

func (cs *cursorState) handle(typ uint16, data []byte) error {
	r := newMsgReader(data)
	switch typ {
	case msgCursorInit:
		if !r.need(9) {
			return protocolError("short cursor INIT")
		}
		cs.setPosition(r.i16(), r.i16())
		r.skip(4) // trail length and frequency
		visible := r.u8() != 0
		cur, ok, err := cs.readCursor(r)
		if err != nil {
			return err
		}
		if ok {
			cs.setShape(cur, visible)
		} else if visible {
			cs.setKind(PointerSystem)
		} else {
			cs.setVisible(false)
		}
	case msgCursorSet:
		if !r.need(5) {
			return protocolError("short cursor SET")
		}
		cs.setPosition(r.i16(), r.i16())
		visible := r.u8() != 0
		cur, ok, err := cs.readCursor(r)
		if err != nil {
			return err
		}
		if ok {
			cs.setShape(cur, visible)
		} else {
			cs.hide()
		}
	case msgCursorMove:
		if !r.need(4) {
			return nil
		}
		cs.setPosition(r.i16(), r.i16())
	case msgCursorHide:
		cs.hide()
	case msgCursorTrail:
		// Trails are not drawn.
	case msgCursorInvalOne:
		if id := r.u64(); r.err == nil {
			cs.mu.Lock()
			if _, ok := cs.cache[id]; ok {
				delete(cs.cache, id)
				cs.cacheN--
			}
			cs.mu.Unlock()
		}
	case msgCursorInvalAll:
		cs.mu.Lock()
		clear(cs.cache)
		cs.cacheN = 0
		cs.mu.Unlock()
	case msgCursorReset:
		cs.mu.Lock()
		clear(cs.cache)
		cs.cacheN = 0
		cs.mu.Unlock()
		cs.setKind(PointerNone)
	}
	return nil
}

func (cs *cursorState) setPosition(x, y int16) {
	cs.mu.Lock()
	cs.x, cs.y = int(x), int(y)
	cs.mu.Unlock()
}

func (cs *cursorState) setVisible(visible bool) {
	cs.mu.Lock()
	cs.visible = visible
	cs.mu.Unlock()
	if !visible {
		cs.setKind(PointerHidden)
	}
}

func (cs *cursorState) hide() {
	cs.mu.Lock()
	cs.visible = false
	cs.kind = PointerHidden
	cs.shape = PointerShape{}
	cs.version++
	cs.mu.Unlock()
	cs.client.notify()
}

func (cs *cursorState) setKind(kind PointerKind) {
	cs.mu.Lock()
	changed := cs.kind != kind || cs.shape.Width != 0
	cs.kind = kind
	cs.shape = PointerShape{}
	cs.visible = kind != PointerHidden
	if changed {
		cs.version++
	}
	cs.mu.Unlock()
	if changed {
		cs.client.notify()
	}
}

func (cs *cursorState) setShape(shape PointerShape, visible bool) {
	cs.mu.Lock()
	cs.kind = PointerBitmap
	cs.shape = shape
	cs.visible = visible
	cs.version++
	cs.mu.Unlock()
	cs.client.notify()
}

// readCursor parses a SpiceCursor starting at r's current offset and returns
// its converted shape. ok is false when the cursor is hidden or of a type we
// cannot convert.
func (cs *cursorState) readCursor(r *msgReader) (PointerShape, bool, error) {
	flags := r.u16()
	if r.err != nil {
		return PointerShape{}, false, protocolError("short cursor")
	}
	if flags&cursorFlagNone != 0 {
		return PointerShape{}, false, nil
	}
	unique := r.u64()
	typ := r.u8()
	width := int(r.u16())
	height := int(r.u16())
	hotX := int(r.u16())
	hotY := int(r.u16())
	if r.err != nil {
		return PointerShape{}, false, protocolError("short cursor header")
	}
	if width <= 0 || height <= 0 || width > maxCursorSide || height > maxCursorSide || width*height > maxCursorPixels {
		return PointerShape{}, false, nil
	}
	if hotX > width {
		hotX = width
	}
	if hotY > height {
		hotY = height
	}
	if flags&cursorFlagFromCache != 0 {
		cs.mu.Lock()
		cached, ok := cs.cache[unique]
		cs.mu.Unlock()
		if !ok {
			return PointerShape{}, false, nil
		}
		cached.HotX, cached.HotY = hotX, hotY
		return cached, true, nil
	}
	data := r.rest()
	shape, ok := convertCursor(typ, width, height, data)
	if !ok {
		return PointerShape{}, false, nil
	}
	shape.HotX, shape.HotY = hotX, hotY
	if flags&cursorFlagCacheMe != 0 {
		cs.mu.Lock()
		if cs.cacheN >= maxCursorCacheN || len(cs.cache) >= maxCursorCacheN {
			clear(cs.cache)
			cs.cacheN = 0
		}
		cs.cache[unique] = shape
		cs.cacheN++
		cs.mu.Unlock()
	}
	return shape, true, nil
}

func convertCursor(typ uint8, width, height int, data []byte) (PointerShape, bool) {
	pixels := width * height
	bpl := (width + 7) / 8
	shape := PointerShape{Width: width, Height: height}
	switch typ {
	case cursorTypeAlpha:
		if len(data) < pixels*4 {
			return PointerShape{}, false
		}
		shape.BGRA = make([]byte, pixels*4)
		copy(shape.BGRA, data[:pixels*4])
		return shape, true
	case cursorTypeMono:
		if len(data) < bpl*height*2 {
			return PointerShape{}, false
		}
		andMask := data[:bpl*height]
		xorMask := data[bpl*height : bpl*height*2]
		shape.BGRA = make([]byte, pixels*4)
		shape.Invert = make([]bool, pixels)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				bit := byte(0x80 >> (x & 7))
				andBit := andMask[y*bpl+x/8]&bit != 0
				xorBit := xorMask[y*bpl+x/8]&bit != 0
				at := (y*width + x) * 4
				switch {
				case andBit && xorBit:
					// Invert the picture under the pointer.
					shape.Invert[y*width+x] = true
				case andBit && !xorBit:
					// Transparent.
				case !andBit && !xorBit:
					shape.BGRA[at+3] = 0xff
				default:
					shape.BGRA[at], shape.BGRA[at+1], shape.BGRA[at+2], shape.BGRA[at+3] = 0xff, 0xff, 0xff, 0xff
				}
			}
		}
		return shape, true
	case cursorTypeColor32:
		if len(data) < pixels*4+bpl*height {
			return PointerShape{}, false
		}
		mask := data[pixels*4:]
		shape.BGRA = make([]byte, pixels*4)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				i := y*width + x
				at := i * 4
				copy(shape.BGRA[at:at+4], data[at:at+4])
				if mask[y*bpl+x/8]&(0x80>>(x&7)) != 0 {
					shape.BGRA[at], shape.BGRA[at+1], shape.BGRA[at+2], shape.BGRA[at+3] = 0, 0, 0, 0
				} else {
					shape.BGRA[at+3] = 0xff
				}
			}
		}
		return shape, true
	case cursorTypeColor16:
		if len(data) < pixels*2+bpl*height {
			return PointerShape{}, false
		}
		mask := data[pixels*2:]
		shape.BGRA = make([]byte, pixels*4)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				i := y*width + x
				pix := binary.LittleEndian.Uint16(data[i*2 : i*2+2])
				b := (pix & 0x1f) << 3
				g := ((pix >> 5) & 0x1f) << 3
				r := ((pix >> 10) & 0x1f) << 3
				at := i * 4
				shape.BGRA[at], shape.BGRA[at+1], shape.BGRA[at+2] = byte(b|b>>5), byte(g|g>>5), byte(r|r>>5)
				if mask[y*bpl+x/8]&(0x80>>(x&7)) == 0 {
					shape.BGRA[at+3] = 0xff
				}
			}
		}
		return shape, true
	case cursorTypeColor4:
		rowBytes := (width + 1) / 2
		pixBytes := rowBytes * height
		if len(data) < pixBytes+64+bpl*height {
			return PointerShape{}, false
		}
		palette := data[pixBytes : pixBytes+64]
		mask := data[pixBytes+64:]
		shape.BGRA = make([]byte, pixels*4)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				b := data[y*rowBytes+x/2]
				var idx byte
				if x&1 == 0 {
					idx = b >> 4
				} else {
					idx = b & 0x0f
				}
				entry := binary.LittleEndian.Uint32(palette[int(idx)*4 : int(idx)*4+4])
				i := y*width + x
				at := i * 4
				shape.BGRA[at] = byte(entry)
				shape.BGRA[at+1] = byte(entry >> 8)
				shape.BGRA[at+2] = byte(entry >> 16)
				if mask[y*bpl+x/8]&(0x80>>(x&7)) == 0 {
					shape.BGRA[at+3] = 0xff
				}
			}
		}
		return shape, true
	default:
		// COLOR8/COLOR24 are not produced by QEMU's QXL and not implemented by
		// the reference clients either; fall back to the system pointer.
		return PointerShape{}, false
	}
}

// Pointer reports the pointer state and a version that changes when it does.
func (cs *cursorState) pointer() (PointerKind, PointerShape, int) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.kind, cs.shape, cs.version
}

// PointerShape returns what the server last said about its pointer, the shape
// when the kind is PointerBitmap, and a version that changes when it does.
func (c *Client) PointerShape() (PointerKind, PointerShape, int) {
	if c.cursor == nil {
		return PointerSystem, PointerShape{}, 1
	}
	return c.cursor.pointer()
}
