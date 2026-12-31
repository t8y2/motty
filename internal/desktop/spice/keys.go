package spice

import (
	"errors"

	"motty/internal/desktop"
)

// ErrUnsupportedCharacter is returned when text or a key names a character
// that has no PC/AT set 1 scancode Motty can send. SPICE's inputs channel has
// no Unicode event, so such text cannot be typed; it is reported rather than
// dropped.
var ErrUnsupportedCharacter = errors.New("spice: character has no keyboard scancode")

// scancode is a PC/AT set 1 scancode and whether Shift is needed for the
// character on a US keyboard. Extended (0xe0-prefixed) keys set bit 8, which
// matches the form Spice Client.KeyDown/KeyUp take.
type scancode struct {
	code  uint32
	shift bool
}

const extended = 0x100

var namedKeys = [...]uint32{
	desktop.KeyEnter:     0x1C,
	desktop.KeyTab:       0x0F,
	desktop.KeyBackspace: 0x0E,
	desktop.KeyEscape:    0x01,
	desktop.KeyDelete:    extended | 0x53,
	desktop.KeyInsert:    extended | 0x52,
	desktop.KeyHome:      extended | 0x47,
	desktop.KeyEnd:       extended | 0x4F,
	desktop.KeyPageUp:    extended | 0x49,
	desktop.KeyPageDown:  extended | 0x51,
	desktop.KeyLeft:      extended | 0x4B,
	desktop.KeyRight:     extended | 0x4D,
	desktop.KeyUp:        extended | 0x48,
	desktop.KeyDown:      extended | 0x50,

	desktop.KeyShift:        0x2A,
	desktop.KeyControl:      0x1D,
	desktop.KeyControlRight: extended | 0x1D,
	desktop.KeyAlt:          0x38,
	desktop.KeyAltRight:     extended | 0x38,
	desktop.KeyMeta:         extended | 0x5B,
	desktop.KeyCapsLock:     0x3A,
	desktop.KeyMenu:         extended | 0x5D,
}

func keyCode(key desktop.Key) uint32 {
	if key >= desktop.KeyF1 && key <= desktop.KeyF12 {
		index := uint32(key - desktop.KeyF1)
		if index < 10 {
			return 0x3B + index
		}
		return 0x57 + index - 10
	}
	if int(key) < len(namedKeys) {
		return namedKeys[key]
	}
	return 0
}

var usRows = [...]struct {
	first          uint32
	plain, shifted string
}{
	{0x02, "1234567890-=", "!@#$%^&*()_+"},
	{0x10, "qwertyuiop[]", "QWERTYUIOP{}"},
	{0x1E, "asdfghjkl;'`", "ASDFGHJKL:\"~"},
	{0x2B, "\\", "|"},
	{0x2C, "zxcvbnm,./", "ZXCVBNM<>?"},
	{0x39, " ", " "},
}

var runeCodes = func() map[rune]scancode {
	table := make(map[rune]scancode, 100)
	for _, row := range usRows {
		for index, r := range row.plain {
			table[r] = scancode{code: row.first + uint32(index)}
		}
		for index, r := range row.shifted {
			if _, taken := table[r]; !taken {
				table[r] = scancode{code: row.first + uint32(index), shift: true}
			}
		}
	}
	table['\n'] = scancode{code: 0x1C}
	table['\r'] = scancode{code: 0x1C}
	table['\t'] = scancode{code: 0x0F}
	return table
}()

func runeCode(r rune) (scancode, bool) {
	code, ok := runeCodes[r]
	return code, ok
}
