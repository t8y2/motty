package x11

import (
	"encoding/binary"
	"testing"
)

func queryExtensionTest(t *testing.T, c *testClient, name string) (major, firstEvent, firstError byte) {
	t.Helper()
	var payload []byte
	put16(&payload, uint16(len(name)))
	put16(&payload, 0)
	payload = append(payload, name...)
	c.send(opQueryExtension, 0, payload)
	rep := c.reply()
	if rep[8] == 0 {
		t.Fatalf("extension %s not present", name)
	}
	return rep[9], rep[10], rep[11]
}

func (c *testClient) xkbUse(major byte) []byte {
	c.t.Helper()
	var payload []byte
	put16(&payload, xkbMajorVersion)
	put16(&payload, xkbMinorVersion)
	c.send(major, xkbReqUseExtension, payload)
	return c.reply()
}

func (c *testClient) xkbSelect(major byte, affectWhich uint16) {
	c.t.Helper()
	var payload []byte
	put16(&payload, 0) // deviceSpec
	put16(&payload, affectWhich)
	put16(&payload, 0) // clear
	put16(&payload, affectWhich)
	put16(&payload, 0) // affectMap
	put16(&payload, 0) // map
	c.send(major, xkbReqSelectEvents, payload)
}

func (c *testClient) xkbGetState(major byte) []byte {
	c.t.Helper()
	c.send(major, xkbReqGetState, nil)
	return c.reply()
}

func (c *testClient) xkbGetMapFull(major byte, full uint16) []byte {
	c.t.Helper()
	var payload []byte
	put16(&payload, 0) // deviceSpec
	put16(&payload, full)
	put16(&payload, 0) // partial
	put16(&payload, 0) // firstType, nTypes (full derives the range)
	put16(&payload, 0) // firstKeySym, nKeySyms
	put16(&payload, 0) // firstKeyAct, nKeyActs
	put16(&payload, 0) // firstKeyBehavior, nKeyBehaviors
	put16(&payload, 0) // virtualMods
	put16(&payload, 0) // firstKeyExplicit, nKeyExplicit
	put16(&payload, 0) // firstModMapKey, nModMapKeys
	put16(&payload, 0) // firstVModMapKey, nVModMapKeys
	put16(&payload, 0) // pad
	c.send(major, xkbReqGetMap, payload)
	return c.reply()
}

func TestXKBUseGetStateAndControls(t *testing.T) {
	server, c := startTestServer(t)
	major, firstEvent, _ := queryExtensionTest(t, c, "XKEYBOARD")
	if firstEvent == 0 {
		t.Fatal("XKB event base is zero")
	}
	rep := c.xkbUse(major)
	if rep[1] != 1 {
		t.Fatalf("UseExtension supported=%d, want 1", rep[1])
	}
	if got, want := binary.LittleEndian.Uint16(rep[8:]), uint16(xkbMajorVersion); got != want {
		t.Fatalf("serverMajor=%d, want %d", got, want)
	}
	if got := binary.LittleEndian.Uint16(rep[10:]); got != xkbMinorVersion {
		t.Fatalf("serverMinor=%d, want %d", got, xkbMinorVersion)
	}

	// Modifier state reflects injected core keys and locking requests.
	if rep := c.xkbGetState(major); rep[8] != 0 || rep[9] != 0 || rep[11] != 0 {
		t.Fatalf("initial state mods=%d base=%d locked=%d", rep[8], rep[9], rep[11])
	}
	// Select state notifications before changing state.
	c.xkbSelect(major, xkbStateNotifyMask)
	c.sync()
	server.SendKey(0, ksShiftL, true, false)
	events := c.syncSkippingEvents()
	notify := findXKBEvent(events, firstEvent, xkbStateNotifyType)
	if notify == nil {
		t.Fatalf("no StateNotify event in %+v", events)
	}
	if notify[9] != byte(shiftMask) || notify[10] != byte(shiftMask) {
		t.Fatalf("StateNotify mods=%#x base=%#x, want shift", notify[9], notify[10])
	}
	rep = c.xkbGetState(major)
	if rep[8] != byte(shiftMask) || rep[9] != byte(shiftMask) || rep[11] != 0 {
		t.Fatalf("shift state mods=%d base=%d locked=%d", rep[8], rep[9], rep[11])
	}
	server.SendKey(0, ksShiftL, false, false)
	c.syncSkippingEvents()

	server.SendKey(0, ksCapsLock, true, false)
	server.SendKey(0, ksCapsLock, false, false)
	c.syncSkippingEvents()
	rep = c.xkbGetState(major)
	if rep[8] != byte(lockMask) || rep[9] != 0 || rep[11] != byte(lockMask) {
		t.Fatalf("caps state mods=%d base=%d locked=%d", rep[8], rep[9], rep[11])
	}
	server.SendKey(0, ksCapsLock, true, false)
	server.SendKey(0, ksCapsLock, false, false)
	c.syncSkippingEvents()

	// LatchLockState changes the locked modifier mask.
	var latch []byte
	put16(&latch, 0)                          // deviceSpec
	latch = append(latch, lockMask, lockMask) // affectModLocks, modLocks
	latch = append(latch, 0, 0, 0, 0, 0, 0)   // group/latch fields
	put16(&latch, 0)
	c.send(major, xkbReqLatchLockState, latch)
	c.syncSkippingEvents()
	rep = c.xkbGetState(major)
	if rep[8] != byte(lockMask) || rep[11] != byte(lockMask) {
		t.Fatalf("latched state mods=%d locked=%d, want %d", rep[8], rep[11], lockMask)
	}
	var unlatch []byte
	put16(&unlatch, 0)
	unlatch = append(unlatch, lockMask, 0)
	unlatch = append(unlatch, 0, 0, 0, 0, 0, 0)
	put16(&unlatch, 0)
	c.send(major, xkbReqLatchLockState, unlatch)
	c.syncSkippingEvents()
	if rep = c.xkbGetState(major); rep[11] != 0 {
		t.Fatalf("unlatched locked=%d, want 0", rep[11])
	}

	// Controls: repeat settings and the per-key repeat bitmap.
	c.send(major, xkbReqGetControls, nil)
	ctrl := c.reply()
	if len(ctrl) != 32+60 {
		t.Fatalf("GetControls reply length = %d, want 92", len(ctrl))
	}
	if ctrl[1] != xkbDeviceID || ctrl[8] != 1 || ctrl[9] != 1 {
		t.Fatalf("controls device=%d mk=%d groups=%d", ctrl[1], ctrl[8], ctrl[9])
	}
	if delay, interval := binary.LittleEndian.Uint16(ctrl[20:]), binary.LittleEndian.Uint16(ctrl[22:]); delay != 500 || interval != 30 {
		t.Fatalf("repeat delay/interval = %d/%d", delay, interval)
	}
	if enabled := binary.LittleEndian.Uint32(ctrl[56:]); enabled != 0x1101 {
		t.Fatalf("enabled controls = %#x, want 0x1101", enabled)
	}
	for i := 60; i < len(ctrl); i++ {
		if ctrl[i] != 0xff {
			t.Fatalf("perKeyRepeat byte %d = %#x, want 0xff", i, ctrl[i])
		}
	}
}

func findXKBEvent(events [][]byte, firstEvent, xkbType byte) []byte {
	for _, ev := range events {
		if ev[0] == firstEvent && ev[1] == xkbType {
			return ev
		}
	}
	return nil
}

func TestXKBGetMapFullShape(t *testing.T) {
	_, c := startTestServer(t)
	major, _, _ := queryExtensionTest(t, c, "XKEYBOARD")
	c.xkbUse(major)
	rep := c.xkbGetMapFull(major, 0x47)
	if got := binary.LittleEndian.Uint16(rep[12:]); got != 0x47 {
		t.Fatalf("present = %#x, want 0x47", got)
	}
	if rep[10] != xkbMinKeyCode || rep[11] != xkbMaxKeyCode {
		t.Fatalf("keycode range = %d..%d", rep[10], rep[11])
	}
	if rep[14] != 0 || rep[15] != 4 || rep[16] != xkbNumTypes {
		t.Fatalf("types first=%d count=%d total=%d", rep[14], rep[15], rep[16])
	}
	if rep[17] != xkbMinKeyCode || rep[20] != xkbKeyCount {
		t.Fatalf("syms first=%d count=%d", rep[17], rep[20])
	}
	if rep[31] != xkbMinKeyCode || rep[32] != xkbKeyCount || rep[33] == 0 {
		t.Fatalf("modmap first=%d count=%d total=%d", rep[31], rep[32], rep[33])
	}
	if got := binary.LittleEndian.Uint16(rep[38:]); got != 0xffff {
		t.Fatalf("virtualMods = %#x, want 0xffff (all slots present)", got)
	}
	body := rep[40:]
	off := 0
	need := func(n int) []byte {
		if off+n > len(body) {
			t.Fatalf("body truncated at %d wanting %d (len %d)", off, n, len(body))
		}
		b := body[off : off+n]
		off += n
		return b
	}
	// Key types: ONE_LEVEL, TWO_LEVEL, ALPHABETIC, KEYPAD.
	wantTypes := []struct {
		mask, realMods, numLevels, entries byte
	}{
		{0, 0, 1, 0},
		{1, 1, 2, 1},
		{3, 3, 2, 2},
		{1, 1, 2, 1},
	}
	for i, want := range wantTypes {
		td := need(8)
		if td[0] != want.mask || td[1] != want.realMods || td[4] != want.numLevels || td[5] != want.entries {
			t.Fatalf("type %d = mask %#x mods %#x levels %d entries %d, want %+v",
				i, td[0], td[1], td[4], td[5], want)
		}
		for j := 0; j < int(want.entries); j++ {
			ent := need(8)
			if ent[0] != 1 {
				t.Fatalf("type %d entry %d inactive", i, j)
			}
		}
	}
	// Key symbols: every key in 8..255 carries group count 1 and width == syms.
	totalSyms := 0
	for code := xkbMinKeyCode; code <= xkbMaxKeyCode; code++ {
		hdr := need(8)
		typeIdx := hdr[0]
		groupInfo := hdr[4]
		width := hdr[5]
		n := int(binary.LittleEndian.Uint16(hdr[6:]))
		if groupInfo&0x0f != 1 {
			t.Fatalf("key %d groupInfo = %#x", code, groupInfo)
		}
		if width == 0 || n != int(width) {
			t.Fatalf("key %d width=%d nSyms=%d", code, width, n)
		}
		syms := need(4 * n)
		totalSyms += n
		switch code {
		case 50:
			if typeIdx != xkbTypeOneLevel || n != 1 || binary.LittleEndian.Uint32(syms) != 0xffe1 {
				t.Fatalf("Shift_L key = type %d n=%d sym %#x", typeIdx, n, binary.LittleEndian.Uint32(syms))
			}
		case 38:
			if typeIdx != xkbTypeAlphabetic || n != 2 || binary.LittleEndian.Uint32(syms) != 'a' || binary.LittleEndian.Uint32(syms[4:]) != 'A' {
				t.Fatalf("AC01 key = type %d n=%d syms %#x %#x", typeIdx, n,
					binary.LittleEndian.Uint32(syms), binary.LittleEndian.Uint32(syms[4:]))
			}
		}
	}
	if got := int(binary.LittleEndian.Uint16(rep[18:])); got != totalSyms {
		t.Fatalf("reply totalKeySyms = %d, parsed %d", got, totalSyms)
	}
	// Virtual modifier map: 16 zero bytes.
	vmods := need(16)
	for i, b := range vmods {
		if b != 0 {
			t.Fatalf("vmod %d = %#x, want 0", i, b)
		}
	}
	// Modifier map: pairs of keycode/modifier byte until 4-byte alignment.
	mods := map[byte]byte{}
	modCount := int(rep[33])
	if modCount == 0 || modCount > xkbKeyCount {
		t.Fatalf("totalModMapKeys = %d", modCount)
	}
	for i := 0; i < modCount; i++ {
		pair := need(2)
		mods[pair[0]] = pair[1]
	}
	for off%4 != 0 {
		need(1)
	}
	if mods[50] != uint8(1<<0) || mods[66] != uint8(1<<1) || mods[77] != uint8(1<<4) {
		t.Fatalf("modmap Shift_L=%#x Caps=%#x Num=%#x", mods[50], mods[66], mods[77])
	}
	if off != len(body) {
		t.Fatalf("GetMap body has %d trailing bytes", len(body)-off)
	}
}

func xkbGetNamesReply(t *testing.T, c *testClient, major byte, which uint32) []byte {
	t.Helper()
	var payload []byte
	put16(&payload, 0) // deviceSpec
	put16(&payload, 0) // pad
	put32(&payload, which)
	c.send(major, xkbReqGetNames, payload)
	return c.reply()
}

func TestXKBGetNamesAndCompatAndIndicators(t *testing.T) {
	server, c := startTestServer(t)
	major, _, _ := queryExtensionTest(t, c, "XKEYBOARD")
	c.xkbUse(major)

	// Empty names request still reports the keymap dimensions.
	empty := xkbGetNamesReply(t, c, major, 0)
	if len(empty) != 32 {
		t.Fatalf("empty GetNames reply length = %d, want 32", len(empty))
	}
	if empty[12] != xkbMinKeyCode || empty[13] != xkbMaxKeyCode || empty[14] != xkbNumTypes ||
		empty[18] != xkbMinKeyCode || empty[19] != xkbKeyCount || binary.LittleEndian.Uint32(empty[20:]) != 0x3 {
		t.Fatalf("empty GetNames fixed fields: %v", empty[:32])
	}

	which := uint32(xkbSupportedNamesMask)
	rep := xkbGetNamesReply(t, c, major, which)
	if got := binary.LittleEndian.Uint32(rep[8:]); got != which {
		t.Fatalf("which = %#x, want %#x", got, which)
	}
	if rep[12] != xkbMinKeyCode || rep[13] != xkbMaxKeyCode || rep[14] != xkbNumTypes || rep[15] != 1 {
		t.Fatalf("names range/types/groupNames = %d %d %d %d", rep[12], rep[13], rep[14], rep[15])
	}
	if binary.LittleEndian.Uint16(rep[16:]) != 0 || rep[18] != xkbMinKeyCode || rep[19] != xkbKeyCount {
		t.Fatalf("names vmods/firstKey/nKeys = %#x %d %d", binary.LittleEndian.Uint16(rep[16:]), rep[18], rep[19])
	}
	if binary.LittleEndian.Uint32(rep[20:]) != 0x3 || rep[24] != 0 || rep[25] != 0 || binary.LittleEndian.Uint16(rep[26:]) != 7 {
		t.Fatalf("names indicators/aliases/ktLevels = %#x %d %d %d", binary.LittleEndian.Uint32(rep[20:]), rep[24], rep[25], binary.LittleEndian.Uint16(rep[26:]))
	}
	body := rep[32:]
	off := 0
	readAtom := func(want string) {
		t.Helper()
		if off+4 > len(body) {
			t.Fatalf("names body truncated before %q", want)
		}
		got := binary.LittleEndian.Uint32(body[off:])
		off += 4
		if wantID := c.internExisting(want); got != wantID {
			t.Fatalf("atom for %q = %d, want %d", want, got, wantID)
		}
	}
	for _, name := range []string{"evdev", "pc105", "pc", "pc105", "complete", "complete"} {
		readAtom(name)
	}
	for _, name := range []string{"ONE_LEVEL", "TWO_LEVEL", "ALPHABETIC", "KEYPAD"} {
		readAtom(name)
	}
	levels := body[off : off+4]
	off += 4
	if string(levels) != string([]byte{1, 2, 2, 2}) {
		t.Fatalf("nLevelsPerType = %v", levels)
	}
	for _, name := range []string{"Any", "Base", "Shift", "Base", "Caps", "Base", "Number"} {
		readAtom(name)
	}
	for _, name := range []string{"Caps Lock", "Num Lock"} {
		readAtom(name)
	}
	// No virtual modifier names.
	readAtom("English (US)")
	if off+248*4 != len(body) {
		t.Fatalf("key names at %d, remaining %d, want %d", off, len(body)-off, 248*4)
	}
	keyName := func(code int) string {
		start := off + (code-xkbMinKeyCode)*4
		b := body[start : start+4]
		n := len(b)
		for n > 0 && b[n-1] == 0 {
			n--
		}
		return string(b[:n])
	}
	for code, want := range map[int]string{38: "AC01", 50: "LFSH", 66: "CAPS", 77: "NMLK"} {
		if got := keyName(code); got != want {
			t.Fatalf("key %d name = %q, want %q", code, got, want)
		}
	}

	// Compat map echoes requested groups and appends one zero mod_def per group.
	var compat []byte
	put16(&compat, 0) // deviceSpec
	compat = append(compat, 0x0f, 0)
	put16(&compat, 0)
	put16(&compat, 0)
	c.send(major, xkbReqGetCompatMap, compat)
	crep := c.reply()
	if len(crep) != 32+4*4 {
		t.Fatalf("GetCompatMap reply length = %d, want 48", len(crep))
	}
	if crep[8] != 0x0f {
		t.Fatalf("compat groups = %#x, want 0x0f", crep[8])
	}
	for i := 32; i < len(crep); i++ {
		if crep[i] != 0 {
			t.Fatalf("compat mod_def pad byte %d = %#x", i, crep[i])
		}
	}

	// Indicator state follows the lock modifiers.
	c.send(major, xkbReqGetIndicatorState, nil)
	istate := c.reply()
	if got := binary.LittleEndian.Uint32(istate[8:]); got != 0 {
		t.Fatalf("initial indicator state = %#x", got)
	}
	server.SendKey(0, ksCapsLock, true, false)
	server.SendKey(0, ksCapsLock, false, false)
	c.send(major, xkbReqGetIndicatorState, nil)
	istate = c.reply()
	if got := binary.LittleEndian.Uint32(istate[8:]); got != 1 {
		t.Fatalf("caps indicator state = %#x, want 1", got)
	}
	server.SendKey(0, ksNumLock, true, false)
	server.SendKey(0, ksNumLock, false, false)
	c.send(major, xkbReqGetIndicatorState, nil)
	istate = c.reply()
	if got := binary.LittleEndian.Uint32(istate[8:]); got != 3 {
		t.Fatalf("caps+num indicator state = %#x, want 3", got)
	}
	// Clear locks.
	server.SendKey(0, ksCapsLock, true, false)
	server.SendKey(0, ksCapsLock, false, false)
	server.SendKey(0, ksNumLock, true, false)
	server.SendKey(0, ksNumLock, false, false)

	var ind []byte
	put16(&ind, 0) // deviceSpec
	put16(&ind, 0) // pad
	put32(&ind, 3) // which
	c.send(major, xkbReqGetIndicatorMap, ind)
	irep := c.reply()
	if len(irep) != 32+2*12 {
		t.Fatalf("GetIndicatorMap reply length = %d, want 56", len(irep))
	}
	if binary.LittleEndian.Uint32(irep[8:]) != 3 || irep[16] != 2 {
		t.Fatalf("indicator map which=%d count=%d", binary.LittleEndian.Uint32(irep[8:]), irep[16])
	}
}

func TestXKBMapNotifyOnKeyboardMappingChange(t *testing.T) {
	server, c := startTestServer(t)
	major, firstEvent, _ := queryExtensionTest(t, c, "XKEYBOARD")
	c.xkbUse(major)
	c.xkbSelect(major, xkbMapNotifyMask)
	c.sync()

	var payload []byte
	payload = append(payload, 9, 1) // first keycode, keysyms per keycode
	put16(&payload, 0)
	put32(&payload, 0xffa0) // NoSymbol replacement for key 9
	c.send(opChangeKeyboardMapping, 1, payload)
	events := c.syncSkippingEvents()
	notify := findXKBEvent(events, firstEvent, xkbMapNotifyType)
	if notify == nil {
		t.Fatalf("no MapNotify in %+v", events)
	}
	if got := binary.LittleEndian.Uint16(notify[10:]); got != xkbKeySymsMask {
		t.Fatalf("MapNotify changed = %#x, want %#x", got, xkbKeySymsMask)
	}
	if notify[12] != xkbMinKeyCode || notify[13] != xkbMaxKeyCode || notify[16] != 9 || notify[17] != 1 {
		t.Fatalf("MapNotify range=%d..%d first=%d n=%d", notify[12], notify[13], notify[16], notify[17])
	}
	if server.keymap[9][0] != 0xffa0 {
		t.Fatalf("keymap[9] = %#x, want 0xffa0", server.keymap[9][0])
	}

	// Partial GetMap returns only the requested keysym range.
	var mapReq []byte
	put16(&mapReq, 0) // deviceSpec
	put16(&mapReq, 0) // full
	put16(&mapReq, xkbKeySymsMask)
	put16(&mapReq, 0)                               // types
	mapReq = append(mapReq, 9, 1, 0, 0, 0, 0, 0, 0) // firstKeySym=9, n=1; rest zero
	put16(&mapReq, 0)                               // virtualMods
	mapReq = append(mapReq, 0, 0, 0, 0, 0, 0)
	c.send(major, xkbReqGetMap, mapReq)
	rep := c.reply()
	if binary.LittleEndian.Uint16(rep[12:]) != xkbKeySymsMask || rep[17] != 9 || rep[20] != 1 {
		t.Fatalf("partial GetMap present=%#x first=%d n=%d", binary.LittleEndian.Uint16(rep[12:]), rep[17], rep[20])
	}
	body := rep[40:]
	if len(body) != 8+4 || binary.LittleEndian.Uint32(body[8:]) != 0xffa0 {
		t.Fatalf("partial GetMap body = %x", body)
	}
}
