package rdp

import (
	"testing"

	"motty/internal/desktop"
)

// A character with no key on a US keyboard goes as a Unicode event, and the
// remote types the character the event carries: it applies none of the
// modifiers it holds to it, Shift and Caps Lock included (measured on a
// Windows server). So the event carries the character as it was typed here, and
// the release the same one, or the press would stay down there. Before, the
// event carried the key's plain character and a capital of another alphabet
// never reached the remote (issue #2968).
func TestACharacterWithoutAUSKeyIsSentAsTyped(t *testing.T) {
	for _, test := range []struct {
		name  string
		base  rune
		typed rune
		want  rune
	}{
		{"plain", 'б', 0, 'б'},
		{"with Shift, or under Caps Lock", 'б', 'Б', 'Б'},
		{"the symbol another layout puts on the key", 'х', '[', '['},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, event := range []desktop.KeyEvent{
				{Rune: test.base, Typed: test.typed, Down: true},
				{Rune: test.base, Typed: test.typed, Down: true, Repeat: true},
				{Rune: test.base, Typed: test.typed},
			} {
				for _, shiftHeld := range []bool{false, true} {
					if got := routeKey(event, shiftHeld); got != (keyRoute{unicode: true, char: test.want}) {
						t.Errorf("%+v with Shift held %v goes as %+v, want Unicode %q alone", event, shiftHeld, got, test.want)
					}
				}
			}
		})
	}
}

// A character with a key on a US keyboard goes as that key's scancode, and the
// remote applies the modifiers it holds itself: a capital typed here is the
// same key with Shift down there or Caps Lock on, not a Unicode event, which an
// application that ignores those drops. The Shift a US keyboard needs for the
// character is added only while it is not down, around the key's own press and
// release.
func TestACharacterWithAUSKeyKeepsItsScancode(t *testing.T) {
	for _, test := range []struct {
		name      string
		event     desktop.KeyEvent
		shiftHeld bool
		want      keyRoute
	}{
		{"a letter", desktop.KeyEvent{Rune: 'a'}, false, keyRoute{code: 0x1E}},
		{"a capital, Shift held", desktop.KeyEvent{Rune: 'a', Typed: 'A'}, true, keyRoute{code: 0x1E}},
		{"a capital, Caps Lock on", desktop.KeyEvent{Rune: 'a', Typed: 'A'}, false, keyRoute{code: 0x1E}},
		{"a digit", desktop.KeyEvent{Rune: '7'}, false, keyRoute{code: 0x08}},
		{"an exclamation mark, Shift down", desktop.KeyEvent{Rune: '!'}, true, keyRoute{code: 0x02}},
		{"an exclamation mark, Shift up", desktop.KeyEvent{Rune: '!'}, false, keyRoute{code: 0x02, shift: true}},
		{"Left Shift", desktop.KeyEvent{Key: desktop.KeyShift}, false, keyRoute{code: 0x2A}},
		{"Left Arrow", desktop.KeyEvent{Key: desktop.KeyLeft}, false, keyRoute{code: 0xE04B}},
		{"F11", desktop.KeyEvent{Key: desktop.KeyF11}, false, keyRoute{code: 0x57}},
		{"a key with no scancode", desktop.KeyEvent{Key: desktop.KeyNone}, false, keyRoute{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, event := range []desktop.KeyEvent{
				{Key: test.event.Key, Rune: test.event.Rune, Typed: test.event.Typed, Down: true},
				{Key: test.event.Key, Rune: test.event.Rune, Typed: test.event.Typed},
			} {
				if got := routeKey(event, test.shiftHeld); got != test.want {
					t.Errorf("%+v with Shift held %v goes as %+v, want %+v", event, test.shiftHeld, got, test.want)
				}
			}
		})
	}
}
