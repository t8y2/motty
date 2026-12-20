package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// A Thai host layout names the digit row by Thai characters; the remote must
// get the key's place (scancode), so its own layout decides what it types.
func TestDesktopKeyEventNonLatinHostLayoutSendsKeyPlace(t *testing.T) {
	for _, c := range []struct {
		text string
		scan uint16
		want rune
	}{
		{"ๅ", 0x02, '1'}, // the 1 key
		{"จ", 0x0A, '9'}, // the 9 key
		{"ข", 0x0C, '-'},
		{"ฝ", 0x35, '/'},
	} {
		key, ok := desktopKeyEvent(gfx.KeyEvent{Text: c.text, Typed: c.text, Win32: gfx.Win32Key{ScanCode: c.scan}})
		if !ok || key.Rune != c.want || key.Typed != 0 {
			t.Fatalf("%q scan %#x = %+v, %v; want Rune %q", c.text, c.scan, key, ok, c.want)
		}
	}
	// No scancode (macOS, Linux): the character stays, sent as a Unicode event.
	if key, _ := desktopKeyEvent(gfx.KeyEvent{Text: "ๅ"}); key.Rune != 'ๅ' {
		t.Fatalf("no scancode: %+v", key)
	}
	// A Latin layout is unchanged.
	if key, _ := desktopKeyEvent(gfx.KeyEvent{Text: "1", Typed: "!", Win32: gfx.Win32Key{ScanCode: 0x02}}); key.Rune != '1' || key.Typed != '!' {
		t.Fatalf("latin: %+v", key)
	}
}
