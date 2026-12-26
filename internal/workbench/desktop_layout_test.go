package workbench

import (
	"testing"

	"motty/internal/desktop"

	"github.com/vivaui/viva/gfx"
)

func TestDesktopAltGrKeepsTheResolvedCharacterAndDoesNotForwardRightAlt(t *testing.T) {
	event, ok := desktopKeyEvent(gfx.KeyEvent{Text: "2", Typed: "@", AltGr: true})
	if !ok || event.Rune != '2' || event.Typed != '@' || !event.Layout {
		t.Fatalf("AltGr event = %+v, %v", event, ok)
	}
	state, remote, session, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	hit := hitOf(t, driver, hitTerminalList.At(int(session.ID)))
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	remote.takeKeys()
	state.desktopKey(session, gfx.KeyEvent{Key: gfx.KeyAltRight, AltGr: true})
	state.desktopKey(session, gfx.KeyEvent{Text: "2", Typed: "@", AltGr: true})
	state.desktopKey(session, gfx.KeyEvent{Text: "2", Release: true, AltGr: true})
	state.desktopKey(session, gfx.KeyEvent{Key: gfx.KeyAltRight, Release: true, AltGr: true})
	keys := remote.takeKeys()
	if len(keys) != 2 || keys[0].Rune != '2' || keys[0].Typed != '@' || !keys[0].Layout || !keys[0].Down || keys[1].Down {
		t.Fatalf("remote keys = %+v", keys)
	}
}

// The right Alt key reaches the remote as itself, so an application that
// listens for the right key (VK_RMENU, used as a voice-input trigger) is not
// given Left Alt instead. AltGr's key is still kept local when it resolves a
// character, as the test above pins.
func TestDesktopRightAltIsSentAsRightAlt(t *testing.T) {
	state, remote, session, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	hit := hitOf(t, driver, hitTerminalList.At(int(session.ID)))
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	remote.takeKeys()
	state.desktopKey(session, gfx.KeyEvent{Key: gfx.KeyAltRight})
	state.desktopKey(session, gfx.KeyEvent{Key: gfx.KeyAltRight, Release: true})
	keys := remote.takeKeys()
	if len(keys) != 2 || keys[0] != (desktop.KeyEvent{Key: desktop.KeyAltRight, Down: true}) ||
		keys[1] != (desktop.KeyEvent{Key: desktop.KeyAltRight}) {
		t.Fatalf("remote keys = %+v, want right Alt down and up", keys)
	}
}

func TestDesktopHeldRightControlMasksMetaRelease(t *testing.T) {
	state, remote, session, _ := desktopNotesState(t)
	state.desktopKey(session, gfx.KeyEvent{Key: gfx.KeyControlRight})
	state.desktopKey(session, gfx.KeyEvent{Key: gfx.KeyMetaLeft})
	remote.takeKeys()
	session.desk.releaseMetaBeforeTyping()
	state.desktopKey(session, gfx.KeyEvent{Key: gfx.KeyControlRight, Release: true})
	keys := remote.takeKeys()
	if len(keys) != 2 || keys[0] != (desktop.KeyEvent{Key: desktop.KeyMeta}) ||
		keys[1] != (desktop.KeyEvent{Key: desktop.KeyControlRight}) {
		t.Fatalf("remote keys = %+v, want Meta up then right Ctrl up", keys)
	}
}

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
