package workbench

import (
	"testing"

	"motty/internal/desktop"

	"github.com/vivaui/viva/gfx"
)

// A key's scancode travels with the character the local layout names it by,
// which stays as it was: RDP sends the scancode for a character a US keyboard
// lacks, while VNC sends the character (a German "ü" must stay "ü" there).
func TestDesktopKeyEventCarriesTheScancodeAndKeepsTheCharacter(t *testing.T) {
	for _, c := range []struct {
		text, typed string
		scan        uint16
		want        desktop.KeyEvent
	}{
		{"ๅ", "ๅ", 0x02, desktop.KeyEvent{Rune: 'ๅ', Scan: 0x02}},             // Thai 1 key
		{"ๅ", "+", 0x02, desktop.KeyEvent{Rune: 'ๅ', Typed: '+', Scan: 0x02}}, // with Shift
		{"ü", "Ü", 0x1A, desktop.KeyEvent{Rune: 'ü', Typed: 'Ü', Scan: 0x1A}}, // German
		{"ๅ", "ๅ", 0, desktop.KeyEvent{Rune: 'ๅ'}},                            // no scancode (macOS, Linux)
	} {
		got, ok := desktopKeyEvent(gfx.KeyEvent{Text: c.text, Typed: c.typed, Win32: gfx.Win32Key{ScanCode: c.scan}})
		if !ok || got != c.want {
			t.Errorf("%q/%q scan %#x = %+v, %v; want %+v", c.text, c.typed, c.scan, got, ok, c.want)
		}
	}
}
