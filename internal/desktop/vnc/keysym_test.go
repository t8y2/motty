package vnc

import (
	"testing"

	"motty/internal/desktop"
)

// Right Alt is Alt_R (0xffea), not Left Alt (0xffe9), so a remote application
// that distinguishes the right key receives it as such.
func TestRightAltUsesRightAltKeysym(t *testing.T) {
	if got := keysymFor(desktop.KeyEvent{Key: desktop.KeyAltRight}); got != 0xffea {
		t.Fatalf("right Alt keysym = %#x, want 0xffea", got)
	}
	if got := keysymFor(desktop.KeyEvent{Key: desktop.KeyAlt}); got != 0xffe9 {
		t.Fatalf("left Alt keysym = %#x, want 0xffe9", got)
	}
}
