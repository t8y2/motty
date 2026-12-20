package rdp

import (
	"testing"

	"motty/internal/desktop"
	"motty/internal/rdpcore/protocol/pdu"
)

// The lock keys this computer has on become the toggle flags of the
// synchronize event the server applies: each key its own bit, so a session that
// has Caps Lock on and Num Lock off tells the server exactly that.
func TestLockKeysBecomeToggleFlags(t *testing.T) {
	for _, test := range []struct {
		name string
		keys desktop.LockKeys
		want uint32
	}{
		{"none", desktop.LockKeys{}, 0},
		{"caps lock", desktop.LockKeys{CapsLock: true}, pdu.SyncCapsLock},
		{"num lock", desktop.LockKeys{NumLock: true}, pdu.SyncNumLock},
		{"scroll lock", desktop.LockKeys{ScrollLock: true}, pdu.SyncScrollLock},
		{"all", desktop.LockKeys{CapsLock: true, NumLock: true, ScrollLock: true},
			pdu.SyncCapsLock | pdu.SyncNumLock | pdu.SyncScrollLock},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := toggleFlags(test.keys); got != test.want {
				t.Errorf("toggle flags = %#x, want %#x", got, test.want)
			}
		})
	}
}

// A keypad digit from this keyboard means Num Lock is on here, so the remote,
// whose Num Lock may not have seen a toggle (Viva reports no Num Lock key), is
// told so before the key: otherwise keypad 1 is End there. The keypad's
// operators and every other key type the same whatever Num Lock is.
func TestOnlyKeypadDigitsNeedNumLock(t *testing.T) {
	for code, want := range map[uint16]bool{
		0x47: true, 0x48: true, 0x49: true, // 7 8 9
		0x4B: true, 0x4C: true, 0x4D: true, // 4 5 6
		0x4F: true, 0x50: true, 0x51: true, // 1 2 3
		0x52: true, 0x53: true, // 0 .
		0x37: false, 0x4A: false, 0x4E: false, // * - +
		0x02: false, 0x35: false, 0x56: false,
		0xE047: false, 0xE04F: false, // Home, End
	} {
		if got := numLockKey(code); got != want {
			t.Errorf("numLockKey(%#x) = %v, want %v", code, got, want)
		}
	}
}

// The record of the remote's lock keys follows the keys it is sent, so the
// synchronize a keypad digit sends restores none of them: Caps Lock pressed in
// the session, then Num Lock turned on here and a keypad digit pressed, leaves
// the remote with both on.
func TestKeysKeepTheRemoteLockRecord(t *testing.T) {
	caps, num := uint32(pdu.SyncCapsLock), uint32(pdu.SyncNumLock)
	for _, test := range []struct {
		name         string
		flags        uint32
		code         uint16
		down, repeat bool
		want         uint32
		sync         bool
	}{
		{"Caps Lock on", 0, 0x3A, true, false, caps, false},
		{"Caps Lock off", caps | num, 0x3A, true, false, num, false},
		{"Caps Lock held", caps, 0x3A, true, true, caps, false},
		{"Caps Lock released", caps, 0x3A, false, false, caps, false},
		{"keypad 1, Num Lock off there", caps, 0x4F, true, false, caps | num, true},
		{"keypad 1, Num Lock on there", caps | num, 0x4F, true, false, caps | num, false},
		{"keypad 1 released", 0, 0x4F, false, false, 0, false},
		{"a letter", caps, 0x1E, true, false, caps, false},
	} {
		flags, sync := keyToggles(test.flags, test.code, test.down, test.repeat)
		if flags != test.want || sync != test.sync {
			t.Errorf("%s: flags %#x, sync %v; want %#x, %v", test.name, flags, sync, test.want, test.sync)
		}
	}
}
