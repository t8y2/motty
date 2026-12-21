package x11

import "testing"

// TestKeymapUsesStandardX11Keycodes guards the keycodes clients assume.
// Clients that read the server's keymap get the same keysym for the keycode
// the server sends whatever the layout is, but viewers that translate a key's
// keycode into a PC scancode themselves (VNC and SPICE viewers such as
// remote-viewer, remote-desktop consoles, games) use the standard Xorg
// evdev (US) keycodes. A key at another keycode typed a different character
// there: w sat at keycode 30 and arrived as u.
func TestKeymapUsesStandardX11Keycodes(t *testing.T) {
	server, c := startTestServer(t)
	id := c.base | 1
	c.createWindow(id, 0, 0, 100, 100, maskKeyPress|maskKeyRelease|maskStructureNotify)
	var payload []byte
	put32(&payload, id)
	c.send(opMapWindow, 0, payload)
	c.nextEvent(evMapNotify)

	cases := []struct {
		keysym uint32
		code   byte
	}{
		// Letter rows at their standard keycodes.
		{'q', 24}, {'w', 25}, {'e', 26}, {'r', 27}, {'t', 28},
		{'y', 29}, {'u', 30}, {'i', 31}, {'o', 32}, {'p', 33},
		{'a', 38}, {'s', 39}, {'d', 40}, {'f', 41}, {'g', 42},
		{'h', 43}, {'j', 44}, {'k', 45}, {'l', 46},
		{'z', 52}, {'x', 53}, {'c', 54}, {'v', 55}, {'b', 56}, {'n', 57}, {'m', 58},
		// Digits, punctuation and named keys.
		{ksEscape, 9}, {'1', 10}, {'0', 19}, {'-', 20}, {'=', 21},
		{ksBackSpace, 22}, {ksTab, 23}, {'[', 34}, {']', 35}, {ksReturn, 36},
		{ksControlL, 37}, {';', 47}, {'\'', 48}, {'`', 49}, {ksShiftL, 50},
		{'\\', 51}, {',', 59}, {'.', 60}, {'/', 61}, {ksShiftR, 62},
		{0xffaa, 63}, // KP_Multiply
		{ksAltL, 64}, {' ', 65}, {ksCapsLock, 66}, {ksF1, 67}, {ksF1 + 11, 96},
		{ksNumLock, 77}, {0xff14, 78}, // Scroll_Lock
		{0xffb7, 79}, {0xffb8, 80}, {0xffb9, 81}, {0xffad, 82},
		{0xffb4, 83}, {0xffb5, 84}, {0xffb6, 85}, {0xffab, 86},
		{0xffb1, 87}, {0xffb2, 88}, {0xffb3, 89}, {0xffb0, 90}, {0xffae, 91},
		{0xff8d, 104},                    // KP_Enter
		{ksControlR, 105}, {0xffaf, 106}, // KP_Divide
		{0xff61, 107}, // Print
		{ksAltR, 108},
		{ksHome, 110}, {ksUp, 111}, {ksPageUp, 112}, {ksLeft, 113},
		{ksRight, 114}, {ksEnd, 115}, {ksDown, 116}, {ksPageDown, 117},
		{ksInsert, 118}, {ksDelete, 119},
		{0xff13, 127}, // Pause
		{ksSuperL, 133}, {ksSuperR, 134}, {ksMenu, 135},
	}
	for _, tc := range cases {
		server.SendKey(id, tc.keysym, true, false)
		ev := c.nextEvent(evKeyPress)
		if ev[1] != tc.code {
			t.Errorf("keysym %#x pressed as keycode %d, want %d", tc.keysym, ev[1], tc.code)
		}
		if got := server.keymap[tc.code][0]; got != tc.keysym {
			t.Errorf("keymap[%d] = %#x, want %#x", tc.code, got, tc.keysym)
		}
		server.SendKey(id, tc.keysym, false, false)
		c.nextEvent(evKeyRelease)
	}

	// Every keysym the layout defines resolves back to its own key, with the
	// shift level marked only for the second column.
	server.mu.Lock()
	defer server.mu.Unlock()
	for code := 8; code <= 254; code++ {
		for col := 0; col < 2; col++ {
			sym := server.keymap[code][col]
			if sym == 0 {
				continue
			}
			gotCode, shift := server.keySymLocked(sym)
			if gotCode != byte(code) || shift != (col == 1) {
				t.Errorf("keysym %#x -> keycode %d shift=%v, want keycode %d shift=%v", sym, gotCode, shift, code, col == 1)
			}
		}
	}
}
