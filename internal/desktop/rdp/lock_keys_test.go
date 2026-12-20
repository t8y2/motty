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
