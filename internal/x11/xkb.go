package x11

import (
	"sort"
)

// XKEYBOARD 1.0 extension. The server exposes the core keymap as a single
// group with the three standard key types needed by common toolkits, so
// clients that translate keysyms through XKB (xkbcommon, Xlib, GTK, Qt) and
// input methods (Fcitx) see the same keyboard the core protocol serves.

const (
	xkbMajorVersion = 1
	xkbMinorVersion = 0
	xkbDeviceID     = 3
	xkbMinKeyCode   = 8
	xkbMaxKeyCode   = 255
	xkbKeyCount     = xkbMaxKeyCode - xkbMinKeyCode + 1
)

// XKB request minor opcodes.
const (
	xkbReqUseExtension      = 0
	xkbReqSelectEvents      = 1
	xkbReqBell              = 3
	xkbReqGetState          = 4
	xkbReqLatchLockState    = 5
	xkbReqGetControls       = 6
	xkbReqSetControls       = 7
	xkbReqGetMap            = 8
	xkbReqSetMap            = 9
	xkbReqGetCompatMap      = 10
	xkbReqSetCompatMap      = 11
	xkbReqGetIndicatorState = 12
	xkbReqGetIndicatorMap   = 13
	xkbReqSetIndicatorMap   = 14
	xkbReqGetNamedIndicator = 15
	xkbReqSetNamedIndicator = 16
	xkbReqGetNames          = 17
	xkbReqSetNames          = 18
	xkbReqGetGeometry       = 19
	xkbReqSetGeometry       = 20
	xkbReqPerClientFlags    = 21
	xkbReqListComponents    = 22
	xkbReqGetKbdByName      = 23
	xkbReqGetDeviceInfo     = 24
	xkbReqSetDeviceInfo     = 25
	xkbReqSetDebuggingFlags = 101
)

// XKB event types carried in byte 1 of events whose type is the extension
// event base.
const (
	xkbNewKeyboardNotifyType = 0
	xkbMapNotifyType         = 1
	xkbStateNotifyType       = 2
)

// XKB event selection masks.
const (
	xkbNewKeyboardNotifyMask = 1 << 0
	xkbMapNotifyMask         = 1 << 1
	xkbStateNotifyMask       = 1 << 2
	xkbControlsNotifyMask    = 1 << 3
	xkbIndicatorStateMask    = 1 << 4
	xkbIndicatorMapMask      = 1 << 5
	xkbNamesNotifyMask       = 1 << 6
	xkbCompatMapNotifyMask   = 1 << 7
	xkbBellNotifyMask        = 1 << 8
	xkbActionMessageMask     = 1 << 9
	xkbAccessXNotifyMask     = 1 << 10
	xkbExtensionDeviceMask   = 1 << 11
)

// XKB state component masks.
const (
	xkbModifierStateMask   = 1 << 0
	xkbModifierBaseMask    = 1 << 1
	xkbModifierLatchedMask = 1 << 2
	xkbModifierLockMask    = 1 << 3
	xkbGroupStateMask      = 1 << 4
	xkbGroupBaseMask       = 1 << 5
	xkbGroupLatchedMask    = 1 << 6
	xkbGroupLockMask       = 1 << 7
	xkbAllStateComponents  = 0x3fff
)

// XKB map component masks.
const (
	xkbKeyTypesMask           = 1 << 0
	xkbKeySymsMask            = 1 << 1
	xkbModifierMapMask        = 1 << 2
	xkbExplicitComponentsMask = 1 << 3
	xkbKeyActionsMask         = 1 << 4
	xkbKeyBehaviorsMask       = 1 << 5
	xkbVirtualModsMask        = 1 << 6
	xkbVirtualModMapMask      = 1 << 7
)

// XKB name detail masks (the same bit layout as the reply's which field).
const (
	xkbKeycodesNameMask    = 1 << 0
	xkbGeometryNameMask    = 1 << 1
	xkbSymbolsNameMask     = 1 << 2
	xkbPhysSymbolsMask     = 1 << 3
	xkbTypesNameMask       = 1 << 4
	xkbCompatNameMask      = 1 << 5
	xkbKeyTypeNamesMask    = 1 << 6
	xkbKTLevelNamesMask    = 1 << 7
	xkbIndicatorNamesMask  = 1 << 8
	xkbKeyNamesMask        = 1 << 9
	xkbKeyAliasesMask      = 1 << 10
	xkbVirtualModNamesMask = 1 << 11
	xkbGroupNamesMask      = 1 << 12
	xkbRGNamesMask         = 1 << 13
	xkbSupportedNamesMask  = 0x3fff
)

const xkbPCFDetectableAutoRepeat = 1 << 0

// Key type indices in the minimal map served by GetMap.
const (
	xkbTypeOneLevel   = 0
	xkbTypeTwoLevel   = 1
	xkbTypeAlphabetic = 2
	xkbTypeKeypad     = 3
	xkbNumTypes       = 4
)

type xkbClient struct {
	selected     uint16
	stateDetails uint16
	mapDetails   uint16
	autoRepeat   bool
}

// registerXKB adds the XKEYBOARD extension and allocates its event and error
// bases. XKB uses one extension event code; the specific event is in byte 1.
func (s *Server) registerXKB() {
	firstEvent := s.nextExtEvent
	s.nextExtEvent++
	firstError := s.nextExtError
	s.nextExtError++
	s.addExtension("XKEYBOARD", firstEvent, firstError, (*Server).xkbRequest)
	s.xkbEventBase = firstEvent
	s.xkbErrorBase = firstError
	s.xkbMajor = s.extByName["XKEYBOARD"]
	s.xkbClients = make(map[*client]*xkbClient)
}

// initXKBKeyboardLocked publishes the XKB rules property and the minimal
// keyboard state X clients read at startup.
func (s *Server) initXKBKeyboardLocked() {
	atom := s.internLocked("_XKB_RULES_NAMES")
	s.root.props[atom] = property{
		typ: atomString, format: 8,
		data: []byte("evdev\x00pc105\x00us\x00\x00\x00"),
	}
}

func (s *Server) xkbClientLocked(c *client) *xkbClient {
	sel := s.xkbClients[c]
	if sel == nil {
		sel = &xkbClient{}
		s.xkbClients[c] = sel
	}
	return sel
}

func (s *Server) xkbRequest(c *client, seq uint16, r *requestReader) {
	switch c.secondByte {
	case xkbReqUseExtension:
		s.xkbUseExtension(c, seq, r)
	case xkbReqSelectEvents:
		s.xkbSelectEvents(c, r)
	case xkbReqBell:
		// Accepted; the host decides whether to make a sound.
	case xkbReqGetState:
		s.xkbGetState(c, seq)
	case xkbReqLatchLockState:
		s.xkbLatchLockState(c, r)
	case xkbReqGetControls:
		s.xkbGetControls(c, seq)
	case xkbReqGetMap:
		s.xkbGetMap(c, seq, r)
	case xkbReqGetCompatMap:
		s.xkbGetCompatMap(c, seq, r)
	case xkbReqGetIndicatorState:
		s.xkbGetIndicatorState(c, seq)
	case xkbReqGetIndicatorMap:
		s.xkbGetIndicatorMap(c, seq, r)
	case xkbReqGetNames:
		s.xkbGetNames(c, seq, r)
	case xkbReqPerClientFlags:
		s.xkbPerClientFlags(c, seq, r)
	case xkbReqListComponents:
		rep := newReply(c.order, 0)
		rep.setType(1)
		rep.setData(xkbDeviceID)
		s.reply(c, seq, rep)
	case xkbReqGetGeometry, xkbReqGetKbdByName, xkbReqGetDeviceInfo, xkbReqGetNamedIndicator:
		rep := newReply(c.order, 0)
		rep.setType(1)
		rep.setData(xkbDeviceID)
		s.reply(c, seq, rep)
	case xkbReqSetDebuggingFlags:
		rep := newReply(c.order, 0)
		rep.setType(1)
		s.reply(c, seq, rep)
	case xkbReqSetControls, xkbReqSetMap, xkbReqSetCompatMap,
		xkbReqSetIndicatorMap, xkbReqSetNamedIndicator, xkbReqSetNames,
		xkbReqSetGeometry, xkbReqSetDeviceInfo:
		// State changes are not supported; accepting them keeps startup
		// paths that configure the keyboard from failing.
	default:
		s.sendErrorLocked(c, seq, errBadRequest, 0, c.secondByte, c.majorOpcode)
	}
}

func (s *Server) xkbUseExtension(c *client, seq uint16, r *requestReader) {
	wantedMajor := r.u16()
	r.u16() // wantedMinor
	supported := wantedMajor == xkbMajorVersion
	rep := newReply(c.order, 0)
	rep.setType(1)
	if supported {
		rep.setData(1)
	}
	rep.setU16(8, xkbMajorVersion)
	rep.setU16(10, xkbMinorVersion)
	s.reply(c, seq, rep)
}

func (s *Server) xkbSelectEvents(c *client, r *requestReader) {
	r.u16() // deviceSpec
	affectWhich := r.u16()
	clear := r.u16()
	selectAll := r.u16()
	affectMap := r.u16()
	mapField := r.u16()

	// Detail fields follow the header for event types in affectWhich that
	// are not cleared or selected with all details.
	detailsMask := affectWhich &^ clear &^ selectAll
	detailSizes := [...]int{
		4, 0, 4, 8, 8, 8, 4, 2, 2, 2, 4, 4,
	}
	var affectState, stateValues uint16
	for bit, size := range detailSizes {
		if detailsMask&(1<<bit) == 0 {
			continue
		}
		if bit == 2 { // StateNotify
			affectState = r.u16()
			stateValues = r.u16()
		} else {
			r.take(size)
		}
	}

	sel := s.xkbClientLocked(c)
	sel.selected &^= affectWhich & clear
	sel.selected |= affectWhich &^ clear
	if stateClear := clear & xkbStateNotifyMask; stateClear != 0 {
		sel.selected &^= xkbStateNotifyMask
	}
	if affectWhich&xkbStateNotifyMask != 0 {
		switch {
		case clear&xkbStateNotifyMask != 0:
			// Deselected above; details stay for a later re-select.
		case selectAll&xkbStateNotifyMask != 0:
			sel.stateDetails = xkbAllStateComponents
		default:
			sel.stateDetails = (sel.stateDetails &^ affectState) | (stateValues & affectState)
			if affectState == 0 && sel.stateDetails == 0 {
				sel.stateDetails = xkbAllStateComponents
			}
		}
	}
	if affectMap != 0 {
		if affectWhich&xkbMapNotifyMask != 0 && clear&xkbMapNotifyMask == 0 {
			sel.mapDetails = (sel.mapDetails &^ affectMap) | (mapField & affectMap)
		}
	} else if selectAll&xkbMapNotifyMask != 0 {
		sel.mapDetails = 0xff
	}
	if affectWhich&xkbMapNotifyMask != 0 && clear&xkbMapNotifyMask == 0 && sel.mapDetails == 0 {
		sel.mapDetails = 0xff
	}
}

func (s *Server) xkbGetState(c *client, seq uint16) {
	base := uint8(s.keyState & 0xff)
	locked := uint8(s.lockKeys & 0xff)
	mods := base | locked
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(xkbDeviceID)
	rep.setU8(8, mods)
	rep.setU8(9, base)
	rep.setU8(10, 0) // latchedMods
	rep.setU8(11, locked)
	rep.setU8(12, 0) // group
	rep.setU8(13, 0) // lockedGroup
	rep.setU16(14, 0)
	rep.setU16(16, 0)
	rep.setU8(18, mods) // compatState
	rep.setU16(24, s.pointerState)
	s.reply(c, seq, rep)
}

func (s *Server) xkbLatchLockState(c *client, r *requestReader) {
	r.u16() // deviceSpec
	affectModLocks := r.u8()
	modLocks := r.u8()
	lockGroup := r.u8()
	_ = r.u8()  // groupLock
	_ = r.u8()  // affectModLatches
	_ = r.u8()  // modLatches
	_ = r.u8()  // pad
	_ = r.u8()  // latchGroup
	_ = r.u16() // groupLatch
	oldBase := uint8(s.keyState & 0xff)
	oldLock := uint8(s.lockKeys & 0xff)
	if affectModLocks != 0 {
		s.lockKeys = uint16((oldLock &^ affectModLocks) | (modLocks & affectModLocks))
		s.xkbNotifyModStateLocked(oldBase, oldLock, 0, 0, s.xkbMajor, xkbReqLatchLockState)
	}
	// Only one keyboard group exists, so LockGroup requests always resolve
	// to group 0 and need no state change.
	_ = lockGroup
}

func (s *Server) xkbGetControls(c *client, seq uint16) {
	const extra = 60 // fixed reply is 92 bytes
	rep := newReply(c.order, extra)
	rep.setType(1)
	rep.setData(xkbDeviceID)
	rep.setU8(8, 1)  // mkDfltBtn
	rep.setU8(9, 1)  // numGroups
	rep.setU8(10, 0) // groupsWrap
	rep.setU16(20, 500)
	rep.setU16(22, 30)
	rep.setU32(56, 0x1101) // RepeatKeys | AccessXFeedback | IgnoreGroupLock
	for i := 60; i < 92; i++ {
		rep.setU8(i, 0xff)
	}
	s.reply(c, seq, rep)
}

func (s *Server) xkbKeyInfo(code int) (typeIndex, width byte, syms []uint32) {
	var pair [2]uint32
	if code >= 0 && code < len(s.keymap) {
		pair = s.keymap[code]
	}
	a, b := pair[0], pair[1]
	if b == 0 || b == a {
		return xkbTypeOneLevel, 1, []uint32{a}
	}
	typeIndex = xkbTypeTwoLevel
	if isAlphabeticPair(a, b) {
		typeIndex = xkbTypeAlphabetic
	}
	return typeIndex, 2, []uint32{a, b}
}

func isAlphabeticPair(a, b uint32) bool {
	return a >= 'a' && a <= 'z' && b == a-('a'-'A') ||
		b >= 'a' && b <= 'z' && a == b-('a'-'A')
}

func (s *Server) xkbGetMap(c *client, seq uint16, r *requestReader) {
	r.u16() // deviceSpec
	full := r.u16()
	partial := r.u16()
	firstTypeIn := r.u8()
	nTypesIn := r.u8()
	firstSymIn := r.u8()
	nSymsIn := r.u8()
	firstActIn := r.u8()
	nActsIn := r.u8()
	firstBehIn := r.u8()
	nBehIn := r.u8()
	_ = r.u16() // virtualMods
	firstExpIn := r.u8()
	nExpIn := r.u8()
	firstModIn := r.u8()
	nModIn := r.u8()
	firstVModIn := r.u8()
	nVModIn := r.u8()

	present := (full | partial) & 0xff
	isFull := func(bit uint16) bool { return full&bit != 0 }

	rangeFor := func(bit uint16, defFirst, defCount int, firstIn, countIn byte) (int, int) {
		if present&bit == 0 {
			return 0, 0
		}
		if isFull(bit) {
			return defFirst, defCount
		}
		first := int(firstIn)
		count := int(countIn)
		maxCode := xkbMaxKeyCode + 1
		if first < defFirst {
			first = defFirst
		}
		if first+count > maxCode {
			count = maxCode - first
		}
		if first >= maxCode || count < 0 {
			return maxCode, 0
		}
		return first, count
	}

	firstType, nTypes := 0, 0
	if present&xkbKeyTypesMask != 0 {
		if isFull(xkbKeyTypesMask) {
			firstType, nTypes = 0, xkbNumTypes
		} else {
			firstType, nTypes = int(firstTypeIn), int(nTypesIn)
			if firstType >= xkbNumTypes {
				firstType, nTypes = xkbNumTypes, 0
			}
			if firstType+nTypes > xkbNumTypes {
				nTypes = xkbNumTypes - firstType
			}
		}
	}
	firstSym, nSymsKeys := rangeFor(xkbKeySymsMask, xkbMinKeyCode, xkbKeyCount, firstSymIn, nSymsIn)
	firstAct, nActs := rangeFor(xkbKeyActionsMask, xkbMinKeyCode, xkbKeyCount, firstActIn, nActsIn)
	firstBeh, nBeh := rangeFor(xkbKeyBehaviorsMask, xkbMinKeyCode, xkbKeyCount, firstBehIn, nBehIn)
	firstExp, nExp := rangeFor(xkbExplicitComponentsMask, xkbMinKeyCode, xkbKeyCount, firstExpIn, nExpIn)
	firstMod, nMod := rangeFor(xkbModifierMapMask, xkbMinKeyCode, xkbKeyCount, firstModIn, nModIn)
	firstVMod, nVMod := rangeFor(xkbVirtualModMapMask, xkbMinKeyCode, xkbKeyCount, firstVModIn, nVModIn)

	// Build the variable part in protocol order: types, syms, actions,
	// behaviors, virtual mods, explicit components, modmap, vmodmap.
	var body []byte
	put8 := func(v byte) { body = append(body, v) }
	put16 := func(v uint16) {
		var b [2]byte
		c.order.PutUint16(b[:], v)
		body = append(body, b[:]...)
	}
	put32 := func(v uint32) {
		var b [4]byte
		c.order.PutUint32(b[:], v)
		body = append(body, b[:]...)
	}
	typeDesc := []struct {
		mask, realMods, numLevels byte
		entries                   []struct{ level, mods byte }
	}{
		{0, 0, 1, nil},
		{1, 1, 2, []struct{ level, mods byte }{{1, 1}}},
		{3, 3, 2, []struct{ level, mods byte }{{1, 1}, {1, 2}}},
		{1, 1, 2, []struct{ level, mods byte }{{1, 1}}},
	}
	if present&xkbKeyTypesMask != 0 {
		for i := firstType; i < firstType+nTypes; i++ {
			t := typeDesc[i]
			put8(t.mask)
			put8(t.realMods)
			put16(0) // virtualMods
			put8(t.numLevels)
			put8(byte(len(t.entries)))
			put8(0) // preserve
			put8(0) // pad
			for _, e := range t.entries {
				put8(1) // active
				put8(e.mods)
				put8(e.level)
				put8(e.mods)
				put16(0)
				put16(0)
			}
		}
	}
	totalSyms := 0
	if present&xkbKeySymsMask != 0 {
		for code := firstSym; code < firstSym+nSymsKeys; code++ {
			typeIndex, width, syms := s.xkbKeyInfo(code)
			put8(typeIndex)
			put8(0)
			put8(0)
			put8(0)
			put8(1) // one group
			put8(width)
			put16(uint16(len(syms)))
			for _, sym := range syms {
				put32(sym)
			}
			totalSyms += len(syms)
		}
	}
	if present&xkbKeyActionsMask != 0 {
		for i := 0; i < nActs; i++ {
			put8(0)
		}
		for len(body)%4 != 0 {
			put8(0)
		}
	}
	// Key behaviors: none.
	// Virtual mods: advertise the 16 standard slots with no real-modifier
	// mappings, matching Xorg's reply shape. Xlib requires a non-empty
	// variable part for a GetMap reply whose fixed part extends past 32 bytes.
	if present&xkbVirtualModsMask != 0 {
		for i := 0; i < 16; i++ {
			put8(0)
		}
	}
	// Explicit components: none.
	modEntries := map[byte]byte{}
	if present&xkbModifierMapMask != 0 {
		for mod := 0; mod < 8; mod++ {
			for _, key := range s.modMap[mod] {
				if int(key) < firstMod || int(key) >= firstMod+nMod {
					continue
				}
				modEntries[key] |= 1 << uint(mod)
			}
		}
	}
	modKeys := make([]int, 0, len(modEntries))
	for key := range modEntries {
		modKeys = append(modKeys, int(key))
	}
	sort.Ints(modKeys)
	if present&xkbModifierMapMask != 0 {
		for _, key := range modKeys {
			put8(byte(key))
			put8(modEntries[byte(key)])
		}
		for len(body)%4 != 0 {
			put8(0)
		}
	}

	rep := newReply(c.order, 8+len(body))
	rep.setType(1)
	rep.setData(xkbDeviceID)
	rep.setU8(10, xkbMinKeyCode)
	rep.setU8(11, xkbMaxKeyCode)
	rep.setU16(12, present)
	rep.setU8(14, byte(firstType))
	rep.setU8(15, byte(nTypes))
	rep.setU8(16, xkbNumTypes)
	rep.setU8(17, byte(firstSym))
	rep.setU16(18, uint16(totalSyms))
	rep.setU8(20, byte(nSymsKeys))
	rep.setU8(21, byte(firstAct))
	rep.setU16(22, 0) // totalActions
	rep.setU8(24, byte(nActs))
	rep.setU8(25, byte(firstBeh))
	rep.setU8(26, byte(nBeh))
	rep.setU8(27, 0) // totalKeyBehaviors
	rep.setU8(28, byte(firstExp))
	rep.setU8(29, byte(nExp))
	rep.setU8(30, 0) // totalKeyExplicit
	rep.setU8(31, byte(firstMod))
	rep.setU8(32, byte(nMod))
	rep.setU8(33, byte(len(modKeys)))
	rep.setU8(34, byte(firstVMod))
	rep.setU8(35, byte(nVMod))
	rep.setU8(36, 0) // totalVModMapKeys
	if present&xkbVirtualModsMask != 0 {
		rep.setU16(38, 0xffff) // all 16 virtual modifier slots have an entry
	} else {
		rep.setU16(38, 0)
	}
	copy(rep.extra()[8:], body)
	s.reply(c, seq, rep)
}

func (s *Server) xkbGetCompatMap(c *client, seq uint16, r *requestReader) {
	r.u16() // deviceSpec
	groups := r.u8() & 0x0f
	r.u8()  // getAllSI
	r.u16() // firstSI
	r.u16() // nSI
	groupCount := 0
	for bit := 0; bit < 4; bit++ {
		if groups&(1<<uint(bit)) != 0 {
			groupCount++
		}
	}
	rep := newReply(c.order, groupCount*4)
	rep.setType(1)
	rep.setData(xkbDeviceID)
	rep.setU8(8, groups)
	// firstSI, nSI and nTotalSI stay zero: no symbol interpretations are
	// advertised. Group compatibility entries are zero mod definitions.
	s.reply(c, seq, rep)
}

func (s *Server) xkbIndicatorState() uint32 {
	var state uint32
	if s.lockKeys&lockMask != 0 {
		state |= 1
	}
	if s.lockKeys&mod2Mask != 0 {
		state |= 2
	}
	return state
}

func (s *Server) xkbGetIndicatorState(c *client, seq uint16) {
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(xkbDeviceID)
	rep.setU32(8, s.xkbIndicatorState())
	s.reply(c, seq, rep)
}

func (s *Server) xkbGetIndicatorMap(c *client, seq uint16, r *requestReader) {
	r.u16() // deviceSpec
	r.u16() // pad
	which := r.u32() & 0x3
	count := 0
	if which&1 != 0 {
		count++
	}
	if which&2 != 0 {
		count++
	}
	rep := newReply(c.order, count*12)
	rep.setType(1)
	rep.setData(xkbDeviceID)
	rep.setU32(8, which)
	rep.setU32(12, s.xkbIndicatorState())
	rep.setU8(16, byte(count))
	s.reply(c, seq, rep)
}

func (s *Server) xkbKeyName(code int) [4]byte {
	if name, ok := xkbKeyNames[byte(code)]; ok {
		return [4]byte{name[0], name[1], name[2], name[3]}
	}
	return [4]byte{'I', byte('0' + code/100), byte('0' + (code/10)%10), byte('0' + code%10)}
}

func (s *Server) xkbGetNames(c *client, seq uint16, r *requestReader) {
	r.u16() // deviceSpec
	r.u16() // pad
	which := r.u32() & xkbSupportedNamesMask
	if which == 0 {
		rep := newReply(c.order, 0)
		rep.setType(1)
		rep.setData(xkbDeviceID)
		rep.setU8(12, xkbMinKeyCode)
		rep.setU8(13, xkbMaxKeyCode)
		rep.setU8(14, xkbNumTypes)
		rep.setU8(18, xkbMinKeyCode)
		rep.setU8(19, xkbKeyCount)
		rep.setU32(20, 0x3)
		rep.setU16(26, 7)
		s.reply(c, seq, rep)
		return
	}

	keycodesName := s.internLocked("evdev")
	geometryName := s.internLocked("pc105")
	symbolsName := s.internLocked("pc")
	physSymbolsName := s.internLocked("pc105")
	typesName := s.internLocked("complete")
	compatName := s.internLocked("complete")
	typeNames := []uint32{
		s.internLocked("ONE_LEVEL"),
		s.internLocked("TWO_LEVEL"),
		s.internLocked("ALPHABETIC"),
		s.internLocked("KEYPAD"),
	}
	typeLevels := []byte{1, 2, 2, 2}
	levelNames := []uint32{
		s.internLocked("Any"),
		s.internLocked("Base"),
		s.internLocked("Shift"),
		s.internLocked("Base"),
		s.internLocked("Caps"),
		s.internLocked("Base"),
		s.internLocked("Number"),
	}
	indicatorNames := []uint32{
		s.internLocked("Caps Lock"),
		s.internLocked("Num Lock"),
	}
	groupNames := []uint32{s.internLocked("English (US)")}

	var body []byte
	put32 := func(v uint32) {
		var b [4]byte
		c.order.PutUint32(b[:], v)
		body = append(body, b[:]...)
	}
	if which&xkbKeycodesNameMask != 0 {
		put32(keycodesName)
	}
	if which&xkbGeometryNameMask != 0 {
		put32(geometryName)
	}
	if which&xkbSymbolsNameMask != 0 {
		put32(symbolsName)
	}
	if which&xkbPhysSymbolsMask != 0 {
		put32(physSymbolsName)
	}
	if which&xkbTypesNameMask != 0 {
		put32(typesName)
	}
	if which&xkbCompatNameMask != 0 {
		put32(compatName)
	}
	if which&xkbKeyTypeNamesMask != 0 {
		for _, atom := range typeNames {
			put32(atom)
		}
	}
	if which&xkbKTLevelNamesMask != 0 {
		body = append(body, typeLevels...)
		for len(body)%4 != 0 {
			body = append(body, 0)
		}
		for _, atom := range levelNames {
			put32(atom)
		}
	}
	if which&xkbIndicatorNamesMask != 0 {
		for _, atom := range indicatorNames {
			put32(atom)
		}
	}
	if which&xkbVirtualModNamesMask != 0 {
		// No virtual modifiers.
	}
	if which&xkbGroupNamesMask != 0 {
		for _, atom := range groupNames {
			put32(atom)
		}
	}
	if which&xkbKeyNamesMask != 0 {
		for code := xkbMinKeyCode; code <= xkbMaxKeyCode; code++ {
			name := s.xkbKeyName(code)
			body = append(body, name[:]...)
		}
	}
	// No key aliases and no radio groups.

	rep := newReply(c.order, len(body))
	rep.setType(1)
	rep.setData(xkbDeviceID)
	rep.setU32(8, which)
	rep.setU8(12, xkbMinKeyCode)
	rep.setU8(13, xkbMaxKeyCode)
	rep.setU8(14, xkbNumTypes)
	if which&xkbGroupNamesMask != 0 {
		rep.setU8(15, 1)
	}
	rep.setU16(16, 0) // virtualMods
	rep.setU8(18, xkbMinKeyCode)
	rep.setU8(19, xkbKeyCount)
	rep.setU32(20, 0x3) // indicators: Caps Lock, Num Lock
	rep.setU8(24, 0)
	rep.setU8(25, 0)
	rep.setU16(26, 7)
	copy(rep.extra(), body)
	s.reply(c, seq, rep)
}

func (s *Server) xkbPerClientFlags(c *client, seq uint16, r *requestReader) {
	r.u16() // deviceSpec
	r.u16() // pad
	change := r.u32()
	value := r.u32()
	r.u32() // ctrlsToChange
	r.u32() // autoCtrls
	r.u32() // autoCtrlsValues
	sel := s.xkbClientLocked(c)
	if change&xkbPCFDetectableAutoRepeat != 0 {
		sel.autoRepeat = value&xkbPCFDetectableAutoRepeat != 0
	}
	var current uint32
	if sel.autoRepeat {
		current |= xkbPCFDetectableAutoRepeat
	}
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(xkbDeviceID)
	rep.setU32(8, 0x1f) // supported flags
	rep.setU32(12, current)
	s.reply(c, seq, rep)
}

// xkbNotifyModStateLocked sends StateNotify to clients that selected it when
// the modifier state changed since oldBase/oldLock were captured.
func (s *Server) xkbNotifyModStateLocked(oldBase, oldLock, keycode, eventType, reqMajor, reqMinor byte) {
	base := uint8(s.keyState & 0xff)
	locked := uint8(s.lockKeys & 0xff)
	if base == oldBase && locked == oldLock {
		return
	}
	var changed uint16
	if base != oldBase {
		changed |= xkbModifierStateMask | xkbModifierBaseMask
	}
	if locked != oldLock {
		changed |= xkbModifierStateMask | xkbModifierLockMask
	}
	mods := base | locked
	for cl, sel := range s.xkbClients {
		if sel.selected&xkbStateNotifyMask == 0 {
			continue
		}
		details := sel.stateDetails
		if details == 0 {
			details = xkbAllStateComponents
		}
		if changed&details == 0 {
			continue
		}
		ev := eventPacket(cl.order, s.xkbEventBase, cl.seq)
		ev[1] = xkbStateNotifyType
		cl.order.PutUint32(ev[4:], s.nowLocked())
		ev[8] = xkbDeviceID
		ev[9] = mods
		ev[10] = base
		ev[11] = 0 // latchedMods
		ev[12] = locked
		ev[13] = 0 // group
		cl.order.PutUint16(ev[14:], 0)
		cl.order.PutUint16(ev[16:], 0)
		ev[18] = 0
		ev[19] = mods // compatState
		ev[20] = 0    // grabMods
		ev[21] = 0
		ev[22] = 0 // lookupMods
		ev[23] = 0
		cl.order.PutUint16(ev[24:], s.pointerState)
		cl.order.PutUint16(ev[26:], changed&details)
		ev[28] = keycode
		ev[29] = eventType
		ev[30] = reqMajor
		ev[31] = reqMinor
		cl.send(ev)
	}
}

func (s *Server) xkbNotifyMapLocked(changed uint16, firstKey, nKeys byte, firstMod, nMod byte) {
	for cl, sel := range s.xkbClients {
		if sel.selected&xkbMapNotifyMask == 0 {
			continue
		}
		details := sel.mapDetails
		if details == 0 {
			details = 0xff
		}
		if changed&details == 0 {
			continue
		}
		ev := eventPacket(cl.order, s.xkbEventBase, cl.seq)
		ev[1] = xkbMapNotifyType
		cl.order.PutUint32(ev[4:], s.nowLocked())
		ev[8] = xkbDeviceID
		ev[9] = 0
		cl.order.PutUint16(ev[10:], changed&details)
		ev[12] = xkbMinKeyCode
		ev[13] = xkbMaxKeyCode
		ev[16] = firstKey
		ev[17] = nKeys
		ev[24] = firstMod
		ev[25] = nMod
		cl.order.PutUint16(ev[28:], 0)
		cl.send(ev)
	}
}

// xkbKeyNames gives the standard evdev names for the keycodes the built-in
// keymap uses, so tools and clients that resolve keys by XKB name agree with
// their keycodes.
var xkbKeyNames = map[byte][4]byte{
	9:   {'E', 'S', 'C', 0},
	10:  {'A', 'E', '0', '1'},
	11:  {'A', 'E', '0', '2'},
	12:  {'A', 'E', '0', '3'},
	13:  {'A', 'E', '0', '4'},
	14:  {'A', 'E', '0', '5'},
	15:  {'A', 'E', '0', '6'},
	16:  {'A', 'E', '0', '7'},
	17:  {'A', 'E', '0', '8'},
	18:  {'A', 'E', '0', '9'},
	19:  {'A', 'E', '1', '0'},
	20:  {'A', 'E', '1', '1'},
	21:  {'A', 'E', '1', '2'},
	22:  {'B', 'K', 'S', 'P'},
	23:  {'T', 'A', 'B', 0},
	24:  {'A', 'D', '0', '1'},
	25:  {'A', 'D', '0', '2'},
	26:  {'A', 'D', '0', '3'},
	27:  {'A', 'D', '0', '4'},
	28:  {'A', 'D', '0', '5'},
	29:  {'A', 'D', '0', '6'},
	30:  {'A', 'D', '0', '7'},
	31:  {'A', 'D', '0', '8'},
	32:  {'A', 'D', '0', '9'},
	33:  {'A', 'D', '1', '0'},
	34:  {'A', 'D', '1', '1'},
	35:  {'A', 'D', '1', '2'},
	36:  {'R', 'T', 'R', 'N'},
	37:  {'L', 'C', 'T', 'L'},
	38:  {'A', 'C', '0', '1'},
	39:  {'A', 'C', '0', '2'},
	40:  {'A', 'C', '0', '3'},
	41:  {'A', 'C', '0', '4'},
	42:  {'A', 'C', '0', '5'},
	43:  {'A', 'C', '0', '6'},
	44:  {'A', 'C', '0', '7'},
	45:  {'A', 'C', '0', '8'},
	46:  {'A', 'C', '0', '9'},
	47:  {'A', 'C', '1', '0'},
	48:  {'A', 'C', '1', '1'},
	49:  {'T', 'L', 'D', 'E'},
	50:  {'L', 'F', 'S', 'H'},
	51:  {'B', 'K', 'S', 'L'},
	52:  {'A', 'B', '0', '1'},
	53:  {'A', 'B', '0', '2'},
	54:  {'A', 'B', '0', '3'},
	55:  {'A', 'B', '0', '4'},
	56:  {'A', 'B', '0', '5'},
	57:  {'A', 'B', '0', '6'},
	58:  {'A', 'B', '0', '7'},
	59:  {'A', 'B', '0', '8'},
	60:  {'A', 'B', '0', '9'},
	61:  {'A', 'B', '1', '0'},
	62:  {'R', 'T', 'S', 'H'},
	63:  {'K', 'P', 'M', 'U'},
	64:  {'L', 'A', 'L', 'T'},
	65:  {'S', 'P', 'C', 'E'},
	66:  {'C', 'A', 'P', 'S'},
	67:  {'F', 'K', '0', '1'},
	68:  {'F', 'K', '0', '2'},
	69:  {'F', 'K', '0', '3'},
	70:  {'F', 'K', '0', '4'},
	71:  {'F', 'K', '0', '5'},
	72:  {'F', 'K', '0', '6'},
	73:  {'F', 'K', '0', '7'},
	74:  {'F', 'K', '0', '8'},
	75:  {'F', 'K', '0', '9'},
	76:  {'F', 'K', '1', '0'},
	77:  {'N', 'M', 'L', 'K'},
	78:  {'S', 'C', 'L', 'K'},
	79:  {'K', 'P', '7', 0},
	80:  {'K', 'P', '8', 0},
	81:  {'K', 'P', '9', 0},
	82:  {'K', 'P', 'S', 'U'},
	83:  {'K', 'P', '4', 0},
	84:  {'K', 'P', '5', 0},
	85:  {'K', 'P', '6', 0},
	86:  {'K', 'P', 'A', 'D'},
	87:  {'K', 'P', '1', 0},
	88:  {'K', 'P', '2', 0},
	89:  {'K', 'P', '3', 0},
	90:  {'K', 'P', '0', 0},
	91:  {'K', 'P', 'D', 'L'},
	95:  {'F', 'K', '1', '1'},
	96:  {'F', 'K', '1', '2'},
	104: {'K', 'P', 'E', 'N'},
	105: {'R', 'C', 'T', 'L'},
	106: {'K', 'P', 'D', 'V'},
	107: {'P', 'R', 'S', 'C'},
	108: {'R', 'A', 'L', 'T'},
	110: {'H', 'O', 'M', 'E'},
	111: {'U', 'P', 0, 0},
	112: {'P', 'G', 'U', 'P'},
	113: {'L', 'E', 'F', 'T'},
	114: {'R', 'G', 'H', 'T'},
	115: {'E', 'N', 'D', 0},
	116: {'D', 'O', 'W', 'N'},
	117: {'P', 'G', 'D', 'N'},
	118: {'I', 'N', 'S', 0},
	119: {'D', 'E', 'L', 'E'},
	127: {'P', 'A', 'U', 'S'},
	133: {'L', 'W', 'I', 'N'},
	134: {'R', 'W', 'I', 'N'},
	135: {'M', 'E', 'N', 'U'},
}
