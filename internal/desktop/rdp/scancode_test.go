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
		{"Left Ctrl", desktop.KeyEvent{Key: desktop.KeyControl}, false, keyRoute{code: 0x1D}},
		{"Right Ctrl", desktop.KeyEvent{Key: desktop.KeyControlRight}, false, keyRoute{code: 0xE01D}},
		{"Left Alt", desktop.KeyEvent{Key: desktop.KeyAlt}, false, keyRoute{code: 0x38}},
		{"Right Alt", desktop.KeyEvent{Key: desktop.KeyAltRight}, false, keyRoute{code: 0xE038}},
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

// A character a US keyboard lacks, from a key whose scancode the system named,
// goes as that scancode alone: the remote layout decides what it types, as it
// does for the letter keys, and applies the modifiers it holds. With a Thai
// layout here and an English one there, the 1 key types 1, not "ๅ". The same
// holds for a non-US Latin layout: a German ü on an English remote types "[".
func TestACharacterWithoutAUSKeyGoesByItsKeysPlace(t *testing.T) {
	for _, test := range []struct {
		name string
		key  desktop.KeyEvent
		want keyRoute
	}{
		{"Thai 1 key", desktop.KeyEvent{Rune: 'ๅ', Scan: 0x02, Down: true}, keyRoute{code: 0x02}},
		{"Thai 1 key with Shift", desktop.KeyEvent{Rune: 'ๅ', Typed: '+', Scan: 0x02, Down: true}, keyRoute{code: 0x02}},
		{"Thai slash key", desktop.KeyEvent{Rune: 'ฝ', Scan: 0x35}, keyRoute{code: 0x35}},
		// Characters a US keyboard has, on other keys: the place still wins.
		{"Thai 2 key, which types /", desktop.KeyEvent{Rune: '/', Scan: 0x03, Down: true}, keyRoute{code: 0x03}},
		{"Thai 3 key, which types -", desktop.KeyEvent{Rune: '-', Scan: 0x04, Down: true}, keyRoute{code: 0x04}},
		{"German z, the US y key", desktop.KeyEvent{Rune: 'z', Scan: 0x15, Down: true}, keyRoute{code: 0x15}},
		{"German #, no Shift added", desktop.KeyEvent{Rune: '#', Scan: 0x2B, Down: true}, keyRoute{code: 0x2B}},
		{"German <, the ISO key", desktop.KeyEvent{Rune: '<', Scan: 0x56, Down: true}, keyRoute{code: 0x56}},
		// The keypad goes by character: its place types a digit only under a Num
		// Lock the remote may not have been told about.
		{"keypad 1", desktop.KeyEvent{Rune: '1', Scan: 0x4F, Down: true}, keyRoute{code: 0x02}},
		{"Russian б", desktop.KeyEvent{Rune: 'б', Typed: 'Б', Scan: 0x33, Down: true}, keyRoute{code: 0x33}},
		{"German ü", desktop.KeyEvent{Rune: 'ü', Typed: 'Ü', Scan: 0x1A, Down: true}, keyRoute{code: 0x1A}},
		{"French é", desktop.KeyEvent{Rune: 'é', Typed: 'É', Scan: 0x03, Down: true}, keyRoute{code: 0x03}},
		{"a scan that is no character key", desktop.KeyEvent{Rune: '☃', Scan: 0x3B, Down: true}, keyRoute{unicode: true, char: '☃'}},
		{"no scancode", desktop.KeyEvent{Rune: 'ๅ', Down: true}, keyRoute{unicode: true, char: 'ๅ'}},
	} {
		for _, shiftHeld := range []bool{false, true} {
			if got := routeKey(test.key, shiftHeld); got != test.want {
				t.Errorf("%s with Shift held %v goes as %+v, want %+v", test.name, shiftHeld, got, test.want)
			}
		}
	}
}

func TestAltGrResolvedCharactersReachRDPAsUnicode(t *testing.T) {
	for _, test := range []struct {
		base, typed rune
	}{
		{'2', '@'}, {'q', '\\'}, {'e', '€'},
	} {
		for _, down := range []bool{true, false} {
			for _, shift := range []bool{true, false} {
				event := desktop.KeyEvent{Rune: test.base, Typed: test.typed, Layout: true, Down: down}
				if got := routeKey(event, shift); got != (keyRoute{unicode: true, char: test.typed}) {
					t.Fatalf("%+v shift=%v: %+v", event, shift, got)
				}
			}
		}
	}
}
