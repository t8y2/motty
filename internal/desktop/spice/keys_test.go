package spice

import (
	"testing"

	"motty/internal/desktop"
)

// Right Alt is the extended (E0-prefixed) Alt key, not Left Alt, so a remote
// application that distinguishes the right key receives it as such.
func TestRightAltUsesExtendedScancode(t *testing.T) {
	if got := keyCode(desktop.KeyAltRight); got != extended|0x38 {
		t.Fatalf("right Alt scancode = %#x, want %#x", got, extended|0x38)
	}
	if got := keyCode(desktop.KeyAlt); got != 0x38 {
		t.Fatalf("left Alt scancode = %#x, want 0x38", got)
	}
}
