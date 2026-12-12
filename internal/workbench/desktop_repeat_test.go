package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

// sentKeys is what the fake remote was given, in order.
func (s *fileDesktop) sentKeys() []desktop.KeyEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]desktop.KeyEvent(nil), s.keys...)
}

// TestAHeldKeyReachesTheDesktopAsARepeat pins the press, the repeat and the
// release of a key held down. An RDP server repeats only a key the client says
// is already down, so the repeat is a press of its own, not silence.
func TestAHeldKeyReachesTheDesktopAsARepeat(t *testing.T) {
	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, false, Options{})
	hit := hitTerminalList.At(int(session.ID))
	send := func(event gfx.KeyEvent) {
		t.Helper()
		event.Target = hit
		if result := state.Key(event); !result.Handled {
			t.Fatalf("key %+v was not handled", event)
		}
	}
	send(gfx.KeyEvent{Text: "a"})
	send(gfx.KeyEvent{Text: "a", Repeat: true})
	send(gfx.KeyEvent{Text: "a", Repeat: true})
	send(gfx.KeyEvent{Text: "a", Release: true})

	want := []desktop.KeyEvent{
		{Rune: 'a', Down: true},
		{Rune: 'a', Down: true, Repeat: true},
		{Rune: 'a', Down: true, Repeat: true},
		{Rune: 'a'},
	}
	if got := remote.sentKeys(); !slices.Equal(got, want) {
		t.Fatalf("remote keys = %+v, want %+v", got, want)
	}
}

// TestCapsLockReachesTheRemoteDesktop pins that the lock key itself is sent to
// the remote: the remote applies the toggle, so a press that became text or
// disappeared would leave it lowercase however much Shift works.
func TestCapsLockReachesTheRemoteDesktop(t *testing.T) {
	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, false, Options{})
	hit := hitTerminalList.At(int(session.ID))
	send := func(event gfx.KeyEvent) {
		t.Helper()
		event.Target = hit
		if result := state.Key(event); !result.Handled {
			t.Fatalf("key %+v was not handled", event)
		}
	}
	send(gfx.KeyEvent{Key: gfx.KeyCapsLock})
	send(gfx.KeyEvent{Key: gfx.KeyCapsLock, Release: true})

	want := []desktop.KeyEvent{
		{Key: desktop.KeyCapsLock, Down: true},
		{Key: desktop.KeyCapsLock},
	}
	if got := remote.sentKeys(); !slices.Equal(got, want) {
		t.Fatalf("remote keys = %+v, want %+v", got, want)
	}
}

// TestACapitalOfAnotherAlphabetReachesTheRemoteAsTyped pins the character a
// key types, as the layout and the lock keys made it, on the key's press,
// repeat and release. A key outside the US keyboard has no scancode for RDP,
// which sends that character as it is because the remote applies no modifier
// of its own to it: sent as the key's plain character, a capital never
// arrived (issue #2968).
func TestACapitalOfAnotherAlphabetReachesTheRemoteAsTyped(t *testing.T) {
	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, false, Options{})
	hit := hitTerminalList.At(int(session.ID))
	send := func(event gfx.KeyEvent) {
		t.Helper()
		event.Target = hit
		if result := state.Key(event); !result.Handled {
			t.Fatalf("key %+v was not handled", event)
		}
	}
	shift := gfx.ModifierShift
	send(gfx.KeyEvent{Text: "б"})
	send(gfx.KeyEvent{Text: "б", Release: true})
	send(gfx.KeyEvent{Key: gfx.KeyShiftLeft, Modifiers: shift})
	send(gfx.KeyEvent{Text: "б", Typed: "Б", Modifiers: shift})
	send(gfx.KeyEvent{Text: "б", Typed: "Б", Modifiers: shift, Repeat: true})
	send(gfx.KeyEvent{Text: "б", Modifiers: shift, Release: true})
	send(gfx.KeyEvent{Key: gfx.KeyShiftLeft, Modifiers: shift, Release: true})
	// Caps Lock capitalizes with no Shift down.
	send(gfx.KeyEvent{Key: gfx.KeyCapsLock})
	send(gfx.KeyEvent{Key: gfx.KeyCapsLock, Release: true})
	send(gfx.KeyEvent{Text: "б", Typed: "Б"})
	send(gfx.KeyEvent{Text: "б", Release: true})

	want := []desktop.KeyEvent{
		{Rune: 'б', Down: true},
		{Rune: 'б'},
		{Key: desktop.KeyShift, Down: true},
		{Rune: 'б', Typed: 'Б', Down: true},
		{Rune: 'б', Typed: 'Б', Down: true, Repeat: true},
		{Rune: 'б', Typed: 'Б'},
		{Key: desktop.KeyShift},
		{Key: desktop.KeyCapsLock, Down: true},
		{Key: desktop.KeyCapsLock},
		{Rune: 'б', Typed: 'Б', Down: true},
		{Rune: 'б', Typed: 'Б'},
	}
	if got := remote.sentKeys(); !slices.Equal(got, want) {
		t.Fatalf("remote keys = %+v, want %+v", got, want)
	}
}
