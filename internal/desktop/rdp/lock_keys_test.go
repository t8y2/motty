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
