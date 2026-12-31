package x11

import (
	"encoding/binary"
	"unicode/utf8"
)

const (
	focusNone        = 0
	focusPointerRoot = 1
)

// Key modifier bits carried in the state field of events.
const (
	shiftMask   = 1 << 0
	lockMask    = 1 << 1
	controlMask = 1 << 2
	mod1Mask    = 1 << 3
	mod2Mask    = 1 << 4
	mod4Mask    = 1 << 6
)

// Keysyms used by the built-in keymap and input injection.
const (
	ksBackSpace = 0xff08
	ksTab       = 0xff09
	ksReturn    = 0xff0d
	ksEscape    = 0xff1b
	ksDelete    = 0xffff
	ksInsert    = 0xff63
	ksHome      = 0xff50
	ksEnd       = 0xff57
	ksPageUp    = 0xff55
	ksPageDown  = 0xff56
	ksLeft      = 0xff51
	ksUp        = 0xff52
	ksRight     = 0xff53
	ksDown      = 0xff54
	ksShiftL    = 0xffe1
	ksShiftR    = 0xffe2
	ksControlL  = 0xffe3
	ksControlR  = 0xffe4
	ksCapsLock  = 0xffe5
	ksAltL      = 0xffe9
	ksAltR      = 0xffea
	ksMetaL     = 0xffe7
	ksMetaR     = 0xffe8
	ksSuperL    = 0xffeb
	ksSuperR    = 0xffec
	ksNumLock   = 0xff7f
	ksF1        = 0xffbe
	ksMenu      = 0xff67
)

// initKeymap installs the standard Xorg evdev (US) keycode layout. Clients
// that read keysyms through the server's mapping work with any consistent
// keymap, but clients that turn keycodes into PC scancodes themselves (VNC and
// SPICE viewers such as remote-viewer, remote-desktop consoles, games) assume
// the standard X11 keycodes, so every key must sit at its usual keycode.
func (s *Server) initKeymap() {
	set := func(code byte, syms ...uint32) {
		for i := 0; i < 2 && i < len(syms); i++ {
			s.keymap[code][i] = syms[i]
		}
	}
	// letters lays one keyboard row's letters at consecutive keycodes, with
	// each letter's capital as the shift level.
	letters := func(first byte, row string) {
		for i := 0; i < len(row); i++ {
			lower := uint32(row[i])
			set(first+byte(i), lower, lower-'a'+'A')
		}
	}
	set(9, ksEscape)
	set(10, '1', '!')
	set(11, '2', '@')
	set(12, '3', '#')
	set(13, '4', '$')
	set(14, '5', '%')
	set(15, '6', '^')
	set(16, '7', '&')
	set(17, '8', '*')
	set(18, '9', '(')
	set(19, '0', ')')
	set(20, '-', '_')
	set(21, '=', '+')
	set(22, ksBackSpace)
	set(23, ksTab)
	letters(24, "qwertyuiop")
	set(34, '[', '{')
	set(35, ']', '}')
	set(36, ksReturn)
	set(37, ksControlL)
	letters(38, "asdfghjkl")
	set(47, ';', ':')
	set(48, '\'', '"')
	set(49, '`', '~')
	set(50, ksShiftL)
	set(51, '\\', '|')
	letters(52, "zxcvbnm")
	set(59, ',', '<')
	set(60, '.', '>')
	set(61, '/', '?')
	set(62, ksShiftR)
	set(63, 0xffaa) // KP_Multiply
	set(64, ksAltL)
	set(65, ' ')
	set(66, ksCapsLock)
	for i := 0; i < 10; i++ {
		set(byte(67+i), ksF1+uint32(i))
	}
	set(77, ksNumLock)
	set(78, 0xff14)  // Scroll_Lock
	set(79, 0xffb7)  // KP_7
	set(80, 0xffb8)  // KP_8
	set(81, 0xffb9)  // KP_9
	set(82, 0xffad)  // KP_Subtract
	set(83, 0xffb4)  // KP_4
	set(84, 0xffb5)  // KP_5
	set(85, 0xffb6)  // KP_6
	set(86, 0xffab)  // KP_Add
	set(87, 0xffb1)  // KP_1
	set(88, 0xffb2)  // KP_2
	set(89, 0xffb3)  // KP_3
	set(90, 0xffb0)  // KP_0
	set(91, 0xffae)  // KP_Decimal
	set(95, ksF1+10) // F11
	set(96, ksF1+11) // F12
	set(104, 0xff8d) // KP_Enter
	set(105, ksControlR)
	set(106, 0xffaf) // KP_Divide
	set(107, 0xff61) // Print
	set(108, ksAltR)
	set(110, ksHome)
	set(111, ksUp)
	set(112, ksPageUp)
	set(113, ksLeft)
	set(114, ksRight)
	set(115, ksEnd)
	set(116, ksDown)
	set(117, ksPageDown)
	set(118, ksInsert)
	set(119, ksDelete)
	set(127, 0xff13) // Pause
	set(133, ksSuperL)
	set(134, ksSuperR)
	set(135, ksMenu)
	s.modMap[0] = []byte{50, 62}
	s.modMap[1] = []byte{66}
	s.modMap[2] = []byte{37, 105}
	s.modMap[3] = []byte{64, 108}
	s.modMap[4] = []byte{77}
	s.modMap[6] = []byte{133, 134}
}

func (s *Server) keySymLocked(keysym uint32) (byte, bool) {
	for code := 8; code <= 254; code++ {
		if s.keymap[code][0] == keysym {
			return byte(code), false
		}
	}
	for code := 8; code <= 254; code++ {
		if s.keymap[code][1] == keysym {
			return byte(code), true
		}
	}
	// Assign the keysym to a scratch keycode and tell clients about the change.
	code := byte(255)
	s.keymap[code] = [2]uint32{keysym, 0}
	s.broadcastMappingNotifyLocked(1, code, 1)
	return code, false
}

func (s *Server) broadcastMappingNotifyLocked(request, first, count byte) {
	for c := range s.clients {
		ev := eventPacket(c.order, evMappingNotify, c.seq)
		ev[4] = request
		ev[5] = first
		ev[6] = count
		c.send(ev)
	}
}

func (s *Server) getKeyboardMapping(c *client, seq uint16, r *requestReader) {
	first := r.u8()
	count := int(r.u8())
	const per = 2
	extra := count * per * 4
	rep := newReply(c.order, extra)
	rep.setType(1)
	rep.setData(per)
	rep.setU32(4, uint32(extra/4))
	data := rep.extra()
	for i := 0; i < count; i++ {
		code := int(first) + i
		for col := 0; col < per; col++ {
			var sym uint32
			if code >= 0 && code < 256 {
				sym = s.keymap[code][col]
			}
			c.order.PutUint32(data[(i*per+col)*4:], sym)
		}
	}
	s.reply(c, seq, rep)
}

func (s *Server) changeKeyboardMapping(c *client, seq uint16, r *requestReader) {
	count := int(c.dataByte)
	first := r.u8()
	per := int(r.u8())
	r.u16()
	if per < 1 {
		s.sendErrorLocked(c, seq, errBadValue, uint32(per), 0, 0)
		return
	}
	if int(first)+count > 256 {
		s.sendErrorLocked(c, seq, errBadValue, uint32(first), 0, 0)
		return
	}
	for i := 0; i < count; i++ {
		code := int(first) + i
		s.keymap[code] = [2]uint32{}
		for col := 0; col < per; col++ {
			sym := r.u32()
			if col < 2 {
				s.keymap[code][col] = sym
			}
		}
	}
	s.xkbNotifyMapLocked(xkbKeySymsMask, byte(first), byte(count), 0, 0)
	s.broadcastMappingNotifyLocked(1, byte(first), byte(count))
	_ = seq
}

func (s *Server) getModifierMapping(c *client, seq uint16, r *requestReader) {
	const per = 4
	extra := 8 * per
	rep := newReply(c.order, extra)
	rep.setType(1)
	rep.setData(byte(per))
	rep.setU32(4, uint32(extra/4))
	data := rep.extra()
	for mod := 0; mod < 8; mod++ {
		keys := s.modMap[mod]
		for i := 0; i < per; i++ {
			var code byte
			if i < len(keys) {
				code = keys[i]
			}
			data[mod*per+i] = code
		}
	}
	s.reply(c, seq, rep)
}

func (s *Server) setModifierMapping(c *client, seq uint16, r *requestReader) {
	per := int(c.dataByte)
	if per == 0 || per > 8 {
		s.sendErrorLocked(c, seq, errBadValue, uint32(per), 0, 0)
		return
	}
	raw := r.take(8 * per)
	for mod := 0; mod < 8; mod++ {
		var keys []byte
		for i := 0; i < per; i++ {
			if code := raw[mod*per+i]; code != 0 {
				keys = append(keys, code)
			}
		}
		s.modMap[mod] = keys
	}
	s.xkbNotifyMapLocked(xkbModifierMapMask, 0, 0, xkbMinKeyCode, xkbKeyCount)
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(0) // MappingSuccess
	s.reply(c, seq, rep)
}

func (s *Server) queryKeymap(c *client, seq uint16, r *requestReader) {
	rep := newReply(c.order, 8)
	rep.setType(1)
	rep.setU32(4, 2)
	for code := 0; code < 256; code++ {
		if s.keyDown[code] {
			rep.extra()[code/8] |= 1 << uint(code%8)
		}
	}
	s.reply(c, seq, rep)
}

func (s *Server) changeKeyboardControl(c *client, seq uint16, r *requestReader) {
	// Ignore keyboard control changes; clients send them during startup.
}

func (s *Server) getKeyboardControl(c *client, seq uint16, r *requestReader) {
	rep := newReply(c.order, 20)
	rep.setType(1)
	rep.setData(1) // globalAutoRepeat
	rep.setU32(4, 5)
	rep.setU32(8, 0) // led mask
	rep.setU8(12, 50)
	rep.setU8(13, 50)
	rep.setU16(14, 0) // bell pitch
	rep.setU16(16, 0) // bell duration
	for i := 0; i < 32; i++ {
		rep.buf[20+i] = 0xff // all keys auto-repeat
	}
	s.reply(c, seq, rep)
}

// setKeyStateLocked adjusts modifier state for a modifier keysym.
func (s *Server) setKeyStateLocked(keysym uint32, down bool, keycode, eventType byte) {
	oldBase := uint8(s.keyState & 0xff)
	oldLock := uint8(s.lockKeys & 0xff)
	defer func() {
		s.xkbNotifyModStateLocked(oldBase, oldLock, keycode, eventType, 0, 0)
	}()
	bit := uint16(0)
	switch keysym {
	case ksShiftL, ksShiftR:
		bit = shiftMask
	case ksControlL, ksControlR:
		bit = controlMask
	case ksAltL, ksAltR:
		bit = mod1Mask
	case ksSuperL, ksSuperR:
		bit = mod4Mask
	case ksCapsLock:
		if down {
			s.lockKeys ^= lockMask
		}
		return
	case ksNumLock:
		if down {
			s.lockKeys ^= mod2Mask
		}
		return
	}
	if bit == 0 {
		return
	}
	if down {
		s.modHeld[bit]++
	} else if s.modHeld[bit] > 0 {
		s.modHeld[bit]--
	}
	s.keyState &^= bit
	if s.modHeld[bit] > 0 {
		s.keyState |= bit
	}
}

// SendKey injects a key press or release with an X keysym into the focused
// window of topID. repeat marks an auto-repeat press.
func (s *Server) SendKey(topID uint32, keysym uint32, down, repeat bool) {
	if keysym == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	code, shift := s.keySymLocked(keysym)
	state := s.pointerState | s.keyState | s.lockKeys
	if shift {
		state |= shiftMask
	}
	if down {
		s.setKeyStateLocked(keysym, true, code, evKeyPress)
		if repeat && s.keyDown[code] {
			// The key is already down; X clients see repeated KeyPress events.
		}
		s.keyDown[code] = true
	} else {
		s.keyDown[code] = false
	}
	s.deliverKeyLocked(topID, code, down, state)
	if !down {
		s.setKeyStateLocked(keysym, false, code, evKeyRelease)
	}
}

func (s *Server) modifierBitForEvent(keysym uint32) uint16 {
	switch keysym {
	case ksShiftL, ksShiftR:
		return shiftMask
	case ksControlL, ksControlR:
		return controlMask
	case ksAltL, ksAltR:
		return mod1Mask
	case ksSuperL, ksSuperR:
		return mod4Mask
	}
	return 0
}

func modifierBit(keysym uint32) (uint16, bool) {
	switch keysym {
	case ksShiftL, ksShiftR:
		return shiftMask, true
	case ksControlL, ksControlR:
		return controlMask, true
	case ksAltL, ksAltR:
		return mod1Mask, true
	case ksSuperL, ksSuperR:
		return mod4Mask, true
	case ksCapsLock, ksNumLock:
		return lockMask, true
	}
	return 0, false
}

func (s *Server) deliverKeyLocked(topID uint32, code byte, down bool, state uint16) {
	focus := s.keyFocusLocked(topID)
	if focus == nil {
		return
	}
	mask := uint32(maskKeyPress)
	evType := byte(evKeyPress)
	if !down {
		mask = maskKeyRelease
		evType = evKeyRelease
	}
	// X11 SetInputFocus permits normal delivery within the focus subtree.
	// Outside it, the key starts at the focus itself, never at a sibling.
	source := focus
	if pointer := s.pointerWindowNowLocked(); windowIsAncestor(focus, pointer) {
		source = pointer
	}
	target := s.inputTargetLocked(source, focus, mask)
	if target == nil {
		return
	}
	top := s.topLevelLocked(target)
	if top == nil {
		return
	}
	dx, dy := s.contentOffsetLocked(target, top)
	topRootX, topRootY := s.topLevelOriginLocked(top)
	rootX, rootY := topRootX+s.pointerTopX, topRootY+s.pointerTopY
	if s.pointerTop != top.id {
		rootX, rootY = topRootX+s.pointerTopX, topRootY+s.pointerTopY
	}
	eventX, eventY := s.pointerTopX-dx, s.pointerTopY-dy
	child := s.childAtLocked(target, eventX, eventY)
	s.sendToSelectedLocked(target, mask, func(cl *client) []byte {
		ev := eventPacket(cl.order, evType, cl.seq)
		ev[1] = code
		cl.order.PutUint32(ev[4:], s.nowLocked())
		cl.order.PutUint32(ev[8:], rootWindowID)
		cl.order.PutUint32(ev[12:], target.id)
		cl.order.PutUint32(ev[16:], child)
		cl.order.PutUint16(ev[20:], uint16(int16(rootX)))
		cl.order.PutUint16(ev[22:], uint16(int16(rootY)))
		cl.order.PutUint16(ev[24:], uint16(int16(eventX)))
		cl.order.PutUint16(ev[26:], uint16(int16(eventY)))
		cl.order.PutUint16(ev[28:], state)
		ev[30] = 1 // same-screen
		return ev
	})
}

// keyFocusLocked bounds keyboard delivery to the presented top-level or
// the client's explicit focus within it.
func (s *Server) keyFocusLocked(topID uint32) *window {
	if s.focus == focusNone {
		return nil
	}
	if s.focus != focusPointerRoot && s.focus != rootWindowID {
		if w := s.windows[s.focus]; w != nil {
			if top := s.topLevelLocked(w); top != nil && (topID == 0 || top.id == topID) {
				return w
			}
		}
	}
	if top := s.windows[topID]; top != nil && s.topLevelLocked(top) == top {
		return top
	}
	return nil
}

func (s *Server) windowAtLocked(root *window, x, y int) *window {
	if root == nil || root.class != 1 {
		return nil
	}
	// Find topmost child containing the point (children are bottom-to-top).
	for i := len(root.children) - 1; i >= 0; i-- {
		child := root.children[i]
		if !child.mapped || !s.viewableLocked(child) {
			continue
		}
		if child.class != 1 {
			// InputOnly windows still receive events over their rectangle.
		}
		cx := x - child.x - child.borderWidth
		cy := y - child.y - child.borderWidth
		if cx >= 0 && cy >= 0 && cx < child.width && cy < child.height {
			if deeper := s.windowAtLocked(child, cx, cy); deeper != nil {
				return deeper
			}
			return child
		}
	}
	return root
}

// childAtLocked returns the child of parent containing the point (x, y)
// expressed in parent's content coordinates, or 0 when none does.
func (s *Server) childAtLocked(parent *window, x, y int) uint32 {
	if parent == nil {
		return 0
	}
	for i := len(parent.children) - 1; i >= 0; i-- {
		child := parent.children[i]
		if !child.mapped || !s.viewableLocked(child) {
			continue
		}
		cx := x - child.x - child.borderWidth
		cy := y - child.y - child.borderWidth
		if cx >= 0 && cy >= 0 && cx < child.width && cy < child.height {
			return child.id
		}
	}
	return 0
}

// SendText types text as key presses, using the scratch keycode for characters
// outside the built-in layout.
func (s *Server) SendText(topID uint32, text string) {
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		text = text[size:]
		if r == utf8.RuneError && size == 0 {
			break
		}
		var keysym uint32
		switch r {
		case '\n', '\r':
			keysym = ksReturn
		case '\t':
			keysym = ksTab
		case '\b':
			keysym = ksBackSpace
		default:
			if r < 0x20 || r == 0x7f {
				continue
			}
			if r < 0x100 {
				keysym = uint32(r)
			} else {
				keysym = 0x01000000 + uint32(r)
			}
		}
		s.SendKey(topID, keysym, true, false)
		s.SendKey(topID, keysym, false, false)
	}
}

// SendPointer moves the pointer into topID at (x, y) in window coordinates
// with the given buttons held (ButtonLeft=1, ButtonMiddle=2, ButtonRight=4,
// ButtonBack=8, ButtonForward=16) and sends the resulting motion and button
// events.
func (s *Server) SendPointer(topID uint32, x, y int, buttons uint8) {
	s.mu.Lock()
	defer s.mu.Unlock()
	top := s.windows[topID]
	if top == nil || s.topLevelLocked(top) != top || top.width <= 0 || top.height <= 0 {
		return
	}
	oldButtons := s.pointerButtons
	// Motion is reported with the pointer state from before this update;
	// button transitions that follow carry that same pre-event state.
	stateBefore := s.buttonStateLocked(oldButtons) | s.keyState | s.lockKeys
	if s.movePointerLocked(top, x, y) {
		s.deliverPointerEventLocked(evMotionNotify, 0, s.motionMaskLocked(), stateBefore)
	}
	for _, held := range heldButtons {
		if oldButtons&held.bit != buttons&held.bit {
			s.sendButtonLocked(held.button, buttons&held.bit != 0, stateBefore)
		}
	}
	s.pointerButtons = buttons
	s.finishButtonGrabLocked()
}

// Refresh the hit path even on a stationary click: a popup may have
// changed hosts since the last motion.
func (s *Server) movePointerLocked(top *window, x, y int) bool {
	x = min(max(x, 0), top.width-1)
	y = min(max(y, 0), top.height-1)
	moved := top.id != s.pointerTop || x != s.pointerTopX || y != s.pointerTopY
	s.pointerTop, s.pointerTopX, s.pointerTopY = top.id, x, y
	ox, oy := s.topLevelOriginLocked(top)
	s.pointerX, s.pointerY = ox+x, oy+y
	s.updatePointerCrossingLocked(notifyNormal)
	return moved
}

// pointerButtonCount is the number of physical buttons: left, middle,
// right, the four wheel directions (4-7) and back/forward (8, 9).
const pointerButtonCount = 9

// heldButtons pairs the SendPointer button bits with their physical button.
var heldButtons = [...]struct {
	bit    uint8
	button byte
}{{1, 1}, {2, 2}, {4, 3}, {8, 8}, {16, 9}}

// buttonStateLocked returns the core Button1-5 state mask for the held
// physical buttons after the pointer mapping.
func (s *Server) buttonStateLocked(buttons uint8) uint16 {
	var mask uint16
	for _, held := range heldButtons {
		if buttons&held.bit == 0 {
			continue
		}
		mask |= buttonStateMask(s.pointerMap[held.button-1])
	}
	return mask
}

func buttonStateMask(logical byte) uint16 {
	if logical < 1 || logical > 5 {
		return 0
	}
	return 1 << (7 + logical)
}

func (s *Server) motionMaskLocked() uint32 {
	mask := uint32(maskPointerMotion)
	for _, held := range heldButtons {
		logical := s.pointerMap[held.button-1]
		if s.pointerButtons&held.bit == 0 || logical == 0 {
			continue
		}
		mask |= maskButtonMotion
		if logical <= 5 {
			mask |= maskButton1Motion << (logical - 1)
		}
	}
	return mask
}

type pointerControl struct {
	accelNumerator, accelDenominator, threshold int16
}

// Xorg's default pointer acceleration: 2/1 above a threshold of 4.
var defaultPointerControl = pointerControl{accelNumerator: 2, accelDenominator: 1, threshold: 4}

func (s *Server) resetDeviceSettings() {
	for i := range s.pointerMap {
		s.pointerMap[i] = byte(i + 1)
	}
	s.pointerControl = defaultPointerControl
	s.screenSaver = defaultScreenSaver
	s.fontPath = defaultFontPath
}

func (s *Server) getPointerMapping(c *client, seq uint16, r *requestReader) {
	rep := newReply(c.order, len(s.pointerMap))
	rep.setType(1)
	rep.setData(byte(len(s.pointerMap)))
	rep.setU32(4, uint32(pad4(len(s.pointerMap))/4))
	copy(rep.extra(), s.pointerMap[:])
	s.reply(c, seq, rep)
}

func (s *Server) setPointerMapping(c *client, seq uint16, r *requestReader) {
	n := int(c.dataByte)
	if n != len(s.pointerMap) {
		s.sendErrorLocked(c, seq, errBadValue, uint32(n), 0, 0)
		return
	}
	next := r.take(n)
	if next == nil {
		s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
		return
	}
	var seen [256]bool
	for _, logical := range next {
		if logical == 0 {
			continue
		}
		if seen[logical] {
			s.sendErrorLocked(c, seq, errBadValue, uint32(logical), 0, 0)
			return
		}
		seen[logical] = true
	}
	status := byte(0) // MappingSuccess
	for _, held := range heldButtons {
		if s.pointerButtons&held.bit != 0 && next[held.button-1] != s.pointerMap[held.button-1] {
			status = 1 // MappingBusy: a button being remapped is down
			break
		}
	}
	if status == 0 {
		copy(s.pointerMap[:], next)
		s.pointerState = s.buttonStateLocked(s.pointerButtons)
	}
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(status)
	s.reply(c, seq, rep)
	if status == 0 {
		s.broadcastMappingNotifyLocked(2, 0, 0) // MappingPointer
	}
}

func (s *Server) changePointerControl(c *client, seq uint16, r *requestReader) {
	numerator, denominator, threshold := r.i16(), r.i16(), r.i16()
	doAccel, doThreshold := r.u8(), r.u8()
	next := s.pointerControl
	if doAccel != 0 {
		switch {
		case numerator < -1:
			s.sendErrorLocked(c, seq, errBadValue, uint32(uint16(numerator)), 0, 0)
			return
		case denominator == 0 || denominator < -1:
			s.sendErrorLocked(c, seq, errBadValue, uint32(uint16(denominator)), 0, 0)
			return
		}
		next.accelNumerator, next.accelDenominator = numerator, denominator
		if numerator == -1 {
			next.accelNumerator = defaultPointerControl.accelNumerator
		}
		if denominator == -1 {
			next.accelDenominator = defaultPointerControl.accelDenominator
		}
	}
	if doThreshold != 0 {
		if threshold < -1 {
			s.sendErrorLocked(c, seq, errBadValue, uint32(uint16(threshold)), 0, 0)
			return
		}
		next.threshold = threshold
		if threshold == -1 {
			next.threshold = defaultPointerControl.threshold
		}
	}
	s.pointerControl = next
}

func (s *Server) getPointerControl(c *client, seq uint16, r *requestReader) {
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setU16(8, uint16(s.pointerControl.accelNumerator))
	rep.setU16(10, uint16(s.pointerControl.accelDenominator))
	rep.setU16(12, uint16(s.pointerControl.threshold))
	s.reply(c, seq, rep)
}

// inputTargetLocked propagates up to the keyboard focus (if set) or the
// presented top-level, stopping at the first interested window.
func (s *Server) inputTargetLocked(win, focus *window, mask uint32) *window {
	for cur := win; cur != nil; cur = cur.parent {
		if cur.eventMaskAny(mask) {
			return cur
		}
		if cur.doNotPropagate&mask != 0 {
			return nil
		}
		if cur == focus || cur == s.root || cur.parent == s.root || cur.parent.isFrame {
			break
		}
	}
	return nil
}

// sendButtonLocked delivers physical button through the pointer mapping; a
// button mapped to zero is disabled.
func (s *Server) sendButtonLocked(button byte, down bool, state uint16) {
	if button == 0 || int(button) > len(s.pointerMap) {
		return
	}
	button = s.pointerMap[button-1]
	if button == 0 {
		return
	}
	mask := uint32(maskButtonPress)
	evType := byte(evButtonPress)
	// The button event keeps its pre-event state. Crossings caused by
	// the grab see the new state, even for a synthetic wheel button.
	if down {
		s.pointerState |= buttonStateMask(button)
	} else {
		s.pointerState &^= buttonStateMask(button)
		mask = maskButtonRelease
		evType = evButtonRelease
	}
	s.deliverPointerEventLocked(evType, button, mask, state)
}

func (s *Server) deliverPointerEventLocked(evType, detail byte, mask uint32, state uint16) {
	target := s.inputTargetLocked(s.pointerWin, nil, mask)
	g := s.pointerGrab
	if g != nil && !g.deliverNormally(target, mask) {
		if g.mask&mask == 0 {
			return
		}
		target = g.window
	}
	if target == nil {
		return
	}
	// The event window can be outside the hit subtree, even in another
	// presented window. Keep the physical pointer path for child and queries.
	rootX, rootY := s.pointerX, s.pointerY
	ox, oy := s.windowOriginForPointerLocked(target)
	evX, evY := rootX-ox, rootY-oy
	child := s.pointerChildLocked(target)
	now := s.nowLocked()
	build := func(cl *client) []byte {
		ev := eventPacket(cl.order, evType, cl.seq)
		ev[1] = detail
		cl.order.PutUint32(ev[4:], now)
		cl.order.PutUint32(ev[8:], rootWindowID)
		cl.order.PutUint32(ev[12:], target.id)
		cl.order.PutUint32(ev[16:], child)
		cl.order.PutUint16(ev[20:], uint16(int16(rootX)))
		cl.order.PutUint16(ev[22:], uint16(int16(rootY)))
		cl.order.PutUint16(ev[24:], uint16(int16(evX)))
		cl.order.PutUint16(ev[26:], uint16(int16(evY)))
		cl.order.PutUint16(ev[28:], state)
		ev[30] = 1
		return ev
	}
	if g != nil {
		g.client.send(build(g.client))
		return
	}
	if evType == evButtonPress {
		// ButtonPress is exclusive. Its recipient acquires an automatic
		// grab with the pointer events selected at the time of the press.
		for cl, selected := range target.eventMasks {
			if selected&maskButtonPress != 0 {
				cl.send(build(cl))
				s.setPointerGrabLocked(&pointerGrab{client: cl, window: target, mask: selected,
					ownerEvents: selected&maskOwnerGrabButton != 0, implicit: true}, now)
				return
			}
		}
	}
	s.sendToSelectedLocked(target, mask, build)
}

// SendWheel emits wheel button press/release pairs at (x, y).
func (s *Server) SendWheel(topID uint32, x, y, stepsX, stepsY int, buttons uint8) {
	if stepsX == 0 && stepsY == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	top := s.windows[topID]
	if top == nil || s.topLevelLocked(top) != top || top.width <= 0 || top.height <= 0 {
		return
	}
	s.pointerButtons = buttons
	s.pointerState = s.buttonStateLocked(buttons)
	s.movePointerLocked(top, x, y)
	press := func(button byte) {
		s.sendButtonLocked(button, true, s.pointerState|s.keyState|s.lockKeys)
		s.sendButtonLocked(button, false, s.pointerState|s.keyState|s.lockKeys)
		s.finishButtonGrabLocked()
	}
	for i := 0; i < stepsY; i++ {
		press(5)
	}
	for i := 0; i < -stepsY; i++ {
		press(4)
	}
	for i := 0; i < stepsX; i++ {
		press(7)
	}
	for i := 0; i < -stepsX; i++ {
		press(6)
	}
}

// SendPointerLeave moves the pointer out of topID's window to the root, as
// when the host cursor leaves the content window. Crossing events are sent to
// the windows the pointer leaves.
func (s *Server) SendPointerLeave(topID uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pointerTop != topID {
		return
	}
	s.pointerTop = 0
	s.pointerTopX, s.pointerTopY = 0, 0
	s.updatePointerCrossingLocked(notifyNormal)
}

// pointerInsideWindowLocked reports whether the pointer is inside w's
// rectangle on the virtual screen.
func (s *Server) pointerInsideWindowLocked(w *window) bool {
	if w == nil {
		return false
	}
	pw := s.pointerWin
	if w == s.root {
		return s.pointerTop != 0 && pw != nil && pw != s.root
	}
	return pw != nil && pw != s.root && (pw == w || windowIsAncestor(w, pw))
}

// pointerChildLocked returns the direct child of w on the path to the window
// containing the pointer, or 0 when the pointer is not inside w. Walking the
// active pointer window avoids picking an overlapping top-level in the
// rootless server's shared virtual root coordinates.
func (s *Server) pointerChildLocked(w *window) uint32 {
	if !s.pointerInsideWindowLocked(w) {
		return 0
	}
	for cur := s.pointerWin; cur != nil; cur = cur.parent {
		if cur.parent == w {
			return cur.id
		}
	}
	return 0
}

func (s *Server) queryPointer(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	rootX, rootY := s.pointerX, s.pointerY
	ox, oy := s.windowOriginForPointerLocked(w)
	winX, winY := rootX-ox, rootY-oy
	child := s.pointerChildLocked(w)
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(1) // same screen
	rep.setU32(8, rootWindowID)
	rep.setU32(12, child)
	rep.setU16(16, uint16(int16(rootX)))
	rep.setU16(18, uint16(int16(rootY)))
	rep.setU16(20, uint16(int16(winX)))
	rep.setU16(22, uint16(int16(winY)))
	rep.setU16(24, s.pointerState|s.keyState|s.lockKeys)
	s.reply(c, seq, rep)
}

func (s *Server) getMotionEvents(c *client, seq uint16, r *requestReader) {
	rep := newReply(c.order, 0)
	rep.setType(1)
	s.reply(c, seq, rep)
}

func (s *Server) translateCoordinates(c *client, seq uint16, r *requestReader) {
	srcID := r.u32()
	dstID := r.u32()
	srcX, srcY := int(r.i16()), int(r.i16())
	src, ok := s.windows[srcID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, srcID, 0, 0)
		return
	}
	dst, ok := s.windows[dstID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, dstID, 0, 0)
		return
	}
	// Absolute coordinates via the top-level windows' root positions.
	absX, absY := s.windowRootOriginLocked(src)
	absX += srcX
	absY += srcY
	dstX, dstY := s.windowRootOriginLocked(dst)
	dx, dy := absX-dstX, absY-dstY
	child := s.childAtLocked(dst, dx, dy)
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(1)
	rep.setU32(8, child)
	rep.setU16(12, uint16(int16(dx)))
	rep.setU16(14, uint16(int16(dy)))
	s.reply(c, seq, rep)
}

func (s *Server) windowRootOriginLocked(w *window) (int, int) {
	return s.topLevelOriginLocked(w)
}

func (s *Server) warpPointer(c *client, seq uint16, r *requestReader) {
	r.u32() // src
	dstID := r.u32()
	srcX, srcY := int(r.i16()), int(r.i16())
	_ = r.u16()
	_ = r.u16()
	dstX, dstY := int(r.i16()), int(r.i16())
	if _, ok := s.windows[dstID]; !ok && dstID != 0 {
		s.sendErrorLocked(c, seq, errBadWindow, dstID, 0, 0)
		return
	}
	if dstID == 0 {
		return
	}
	// Rootless windows do not track a shared root pointer position across
	// windows; moving into a window is done by the workbench itself.
	_, _ = srcX, srcY
	_, _ = dstX, dstY
}

func (s *Server) setInputFocus(c *client, seq uint16, r *requestReader) {
	revert := c.dataByte
	wid := r.u32()
	_ = r.u32() // time
	if wid != 0 && wid != 1 && wid != rootWindowID {
		w, ok := s.windows[wid]
		if !ok {
			s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
			return
		}
		if !s.viewableLocked(w) {
			s.sendErrorLocked(c, seq, errBadMatch, 0, 0, 0)
			return
		}
	}
	old := s.focus
	if old == wid {
		return
	}
	s.focus = wid
	if oldWindow, ok := s.windows[old]; ok {
		s.sendFocusChangeLocked(oldWindow, evFocusOut, 3, 0)
	}
	if newWindow, ok := s.windows[wid]; ok {
		s.sendFocusChangeLocked(newWindow, evFocusIn, 3, 0)
	}
	_ = revert
}

func (s *Server) sendFocusChangeLocked(w *window, evType, detail, mode byte) {
	if w == nil || w.client == nil {
		return
	}
	s.sendToSelectedLocked(w, maskFocusChange, func(cl *client) []byte {
		ev := eventPacket(cl.order, evType, cl.seq)
		ev[1] = detail
		cl.order.PutUint32(ev[4:], w.id)
		ev[8] = mode
		return ev
	})
}

func (s *Server) getInputFocus(c *client, seq uint16, r *requestReader) {
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(1) // revert to PointerRoot
	rep.setU32(8, s.focus)
	s.reply(c, seq, rep)
}

type pointerGrab struct {
	client                *client
	window                *window
	mask                  uint32
	ownerEvents, implicit bool
}

// With owner-events, a grab only redirects events the grabbing client
// would not already receive through normal selection.
func (g *pointerGrab) deliverNormally(w *window, mask uint32) bool {
	return g.ownerEvents && w.eventMaskFor(g.client)&mask != 0
}

func (s *Server) setPointerGrabLocked(g *pointerGrab, when uint32) {
	from := s.pointerWin
	if s.pointerGrab != nil {
		from = s.pointerGrab.window
	}
	s.emitCrossingLocked(from, g.window, notifyGrab)
	s.pointerGrab, s.lastPointerGrab = g, when
}

func (s *Server) releasePointerLocked() {
	from := s.pointerGrab.window
	s.pointerGrab = nil
	s.emitCrossingLocked(from, s.pointerWin, notifyUngrab)
}

func (s *Server) finishButtonGrabLocked() {
	// The core state field omits buttons above five, which still hold a grab.
	if s.pointerGrab != nil && s.pointerGrab.implicit && s.motionMaskLocked()&maskButtonMotion == 0 {
		s.releasePointerLocked()
	}
}

func (s *Server) pointerGrabTimeLocked(when uint32) (uint32, bool) {
	now := s.nowLocked()
	if when == 0 {
		return now, true
	}
	return when, int32(when-s.lastPointerGrab) >= 0 && int32(now-when) >= 0
}

func (s *Server) grabPointer(c *client, seq uint16, r *requestReader) {
	id := r.u32()
	mask := r.u16()
	r.u8()  // pointer mode
	r.u8()  // keyboard mode
	r.u32() // confine-to
	r.u32() // cursor
	when, valid := s.pointerGrabTimeLocked(r.u32())
	w := s.windows[id]
	if w == nil {
		s.sendErrorLocked(c, seq, errBadWindow, id, 0, 0)
		return
	}
	rep := newReply(c.order, 0)
	rep.setType(1)
	switch {
	case s.pointerGrab != nil && s.pointerGrab.client != c:
		rep.setData(1) // AlreadyGrabbed
	case !valid:
		rep.setData(2) // InvalidTime
	case !s.viewableLocked(w):
		rep.setData(3) // GrabNotViewable
	default:
		s.setPointerGrabLocked(&pointerGrab{client: c, window: w, mask: uint32(mask), ownerEvents: c.dataByte != 0}, when)
	}
	s.reply(c, seq, rep)
}

func (s *Server) ungrabPointer(c *client, seq uint16, r *requestReader) {
	if _, valid := s.pointerGrabTimeLocked(r.u32()); valid && s.pointerGrab != nil && s.pointerGrab.client == c {
		s.releasePointerLocked()
	}
}

func (s *Server) changeActivePointerGrab(c *client, seq uint16, r *requestReader) {
	r.u32() // cursor
	_, valid := s.pointerGrabTimeLocked(r.u32())
	mask := r.u16()
	if g := s.pointerGrab; valid && g != nil && g.client == c {
		g.mask = uint32(mask)
	}
}

func (s *Server) grabKeyboard(c *client, seq uint16, r *requestReader) {
	r.u32()
	r.u32()
	r.u32()
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(0)
	s.reply(c, seq, rep)
}

func (s *Server) ungrabKeyboard(c *client, seq uint16, r *requestReader) {
	r.u32()
}

func (s *Server) sendEventRequest(c *client, seq uint16, r *requestReader) {
	propagate := c.dataByte != 0
	destID := r.u32()
	eventMask := r.u32()
	event := r.take(32)
	if len(event) < 32 {
		return
	}
	dest, ok := s.windows[destID]
	if !ok {
		return
	}
	evType := event[0] & 0x7f
	if evType == evSelectionNotify && destID == rootWindowID {
		if s.handleInternalSelectionNotifyLocked(c, event) {
			return
		}
	}
	if evType == evClientMessage && destID == rootWindowID {
		if s.handleWMClientMessageLocked(c, event) {
			return
		}
	}
	send := func(target *client) {
		ev := make([]byte, 32)
		copy(ev, event)
		ev[0] = evType | 0x80 // send_event
		fixupSentEvent(ev, evType, c.order, target.order, target.seq)
		target.send(ev)
	}
	if eventMask == 0 {
		if dest.client != nil {
			send(dest.client)
		}
		return
	}
	delivered := false
	for cur := dest; cur != nil; cur = cur.parent {
		for cl := range s.clients {
			if cur.eventMaskFor(cl)&eventMask != 0 {
				send(cl)
				delivered = true
			}
		}
		if delivered || !propagate || cur.doNotPropagate&eventMask != 0 || cur == s.root {
			break
		}
	}
	_ = seq
}

// fixupSentEvent rewrites an XSendEvent payload for the receiving client: the
// event is in the sender's byte order, so fields are swapped when the clients
// disagree, and the sequence number is the receiver's last processed request,
// which is what libX11/libXcb validate received events against.
func fixupSentEvent(ev []byte, evType byte, from, to binary.ByteOrder, seq uint16) {
	if from != to {
		swap16 := func(off int) {
			v := from.Uint16(ev[off:])
			to.PutUint16(ev[off:], v)
		}
		swap32 := func(off int) {
			v := from.Uint32(ev[off:])
			to.PutUint32(ev[off:], v)
		}
		// Event layouts are fixed by the core protocol; swap only the
		// fields present in each type so opaque padding stays untouched.
		switch evType {
		case evKeyPress, evKeyRelease, evButtonPress, evButtonRelease, evMotionNotify:
			swap32(4)
			swap32(8)
			swap32(12)
			swap32(16)
			for off := 20; off <= 28; off += 2 {
				swap16(off)
			}
		case evEnterNotify, evLeaveNotify:
			swap32(4)
			swap32(8)
			swap32(12)
			swap32(16)
			for off := 20; off <= 28; off += 2 {
				swap16(off)
			}
		case evFocusIn, evFocusOut:
			swap32(4)
		case evExpose:
			swap32(4)
			for off := 8; off <= 16; off += 2 {
				swap16(off)
			}
		case evGraphicsExpose:
			swap32(4)
			for off := 8; off <= 18; off += 2 {
				swap16(off)
			}
		case evNoExpose:
			swap32(4)
			swap16(8)
			swap16(10)
		case evVisibilityNotify:
			swap32(4)
		case evCreateNotify:
			swap32(4)
			swap32(8)
			for off := 12; off <= 20; off += 2 {
				swap16(off)
			}
		case evDestroyNotify, evUnmapNotify, evMapNotify, evMapRequest:
			swap32(4)
			swap32(8)
		case evReparentNotify:
			swap32(4)
			swap32(8)
			swap32(12)
			swap16(16)
			swap16(18)
		case evConfigureNotify:
			swap32(4)
			swap32(8)
			swap32(12)
			for off := 16; off <= 24; off += 2 {
				swap16(off)
			}
		case evConfigureRequest:
			swap32(4)
			swap32(8)
			for off := 12; off <= 22; off += 2 {
				swap16(off)
			}
		case evGravityNotify:
			swap32(4)
			swap32(8)
			swap16(12)
			swap16(14)
		case evResizeRequest:
			swap32(4)
			swap16(8)
			swap16(10)
		case evCirculateNotify, evCirculateRequest:
			swap32(4)
			swap32(8)
		case evPropertyNotify:
			swap32(4)
			swap32(8)
			swap32(12)
		case evSelectionClear:
			swap32(4)
			swap32(8)
			swap32(12)
		case evSelectionRequest:
			for off := 4; off <= 24; off += 4 {
				swap32(off)
			}
		case evSelectionNotify:
			for off := 4; off <= 20; off += 4 {
				swap32(off)
			}
		case evColormapNotify:
			swap32(4)
			swap32(8)
		case evClientMessage:
			swap32(4)
			swap32(8)
			if ev[1] == 32 {
				for off := 12; off <= 28; off += 4 {
					swap32(off)
				}
			} else if ev[1] == 16 {
				for off := 12; off <= 30; off += 2 {
					swap16(off)
				}
			}
		case evMappingNotify:
		default:
			if evType == evGenericEvent {
				swap32(4)
				swap32(8)
				swap16(12)
			}
		}
	}
	to.PutUint16(ev[2:], seq)
}

func (s *Server) sendTakeFocusLocked(w *window) {
	if w == nil || w.client == nil || !w.takeFocusProtocol {
		return
	}
	protocols := s.atomNames["WM_PROTOCOLS"]
	takeFocus := s.atomNames["WM_TAKE_FOCUS"]
	if protocols == 0 || takeFocus == 0 {
		return
	}
	ts := s.nowLocked()
	if ts == 0 {
		ts = 1
	}
	cl := w.client
	ev := eventPacket(cl.order, evClientMessage, cl.seq)
	ev[1] = 32
	cl.order.PutUint32(ev[4:], w.id)
	cl.order.PutUint32(ev[8:], protocols)
	cl.order.PutUint32(ev[12:], takeFocus)
	cl.order.PutUint32(ev[16:], ts)
	cl.send(ev)
}

func (s *Server) defocusTopLocked(old *window) {
	if old == nil {
		return
	}
	s.sendFocusChangeLocked(old, evFocusOut, 3, 0)
	if s.focus != focusNone && s.focus != focusPointerRoot && s.focus != rootWindowID && s.focus != old.id && s.windowInSubtreeLocked(s.focus, old) {
		if focused := s.windows[s.focus]; focused != nil {
			s.sendFocusChangeLocked(focused, evFocusOut, 3, 0)
		}
		s.focus = focusPointerRoot
	} else if s.focus == old.id {
		s.focus = focusPointerRoot
	}
}

func (s *Server) focusTopLocked(top *window) {
	if !top.noInputHint {
		s.sendFocusChangeLocked(top, evFocusIn, 3, 0)
	}
	if top.takeFocusProtocol {
		s.sendTakeFocusLocked(top)
	}
}

// SendFocus tells the server that topID is the active Motty window. It sends
// FocusIn/FocusOut and ICCCM WM_TAKE_FOCUS when the active top-level changes;
// for globally active windows (WM_HINTS.input=False with WM_TAKE_FOCUS), the
// client assigns input focus to its own window or focus proxy.
func (s *Server) SendFocus(topID uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if topID == 0 {
		if old, ok := s.windows[s.activeTop]; ok {
			s.defocusTopLocked(old)
		}
		s.activeTop = 0
		s.rehostPopupsLocked()
		return
	}
	top, ok := s.windows[topID]
	if !ok || s.topLevelLocked(top) != top {
		return
	}
	if s.activeTop == topID {
		return
	}
	if old, ok := s.windows[s.activeTop]; ok {
		s.defocusTopLocked(old)
	}
	s.activeTop = topID
	s.focusTopLocked(top)
	s.rehostPopupsLocked()
}

// resetPointer initialises pointer tracking.
func (s *Server) resetPointer() {
	s.pointerTop = 0
	s.pointerTopX, s.pointerTopY = 0, 0
	s.pointerX, s.pointerY = 0, 0
	s.pointerWin = s.root
}
