package spice

import (
	"testing"

	"motty/internal/desktop"
)

func TestRightControlUsesExtendedScancode(t *testing.T) {
	if got := keyCode(desktop.KeyControlRight); got != extended|0x1D {
		t.Fatalf("right Ctrl scancode = %#x, want %#x", got, extended|0x1D)
	}
	if got := keyCode(desktop.KeyControl); got != 0x1D {
		t.Fatalf("left Ctrl scancode = %#x, want 0x1D", got)
	}
}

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
