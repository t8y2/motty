package workbench

import (
	"slices"
	"sync"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

// spiceClipboardDesktop is a SPICE session: it records what was offered to the
// guest clipboard and the keys sent, and hands out a remote copy when set.
type spiceClipboardDesktop struct {
	*fileDesktop
	mu     sync.Mutex
	copied string
}

func (s *spiceClipboardDesktop) Info() desktop.Info { return desktop.Info{Protocol: "SPICE"} }

func (s *spiceClipboardDesktop) RemoteClipboard() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := s.copied
	s.copied = ""
	return text, text != ""
}

// SPICE pastes through the guest clipboard: the text is offered to the guest
// agent and Ctrl+V is pressed there, rather than typed as key events that
// cannot carry non-Latin text and arrive with Ctrl still held.
func TestDesktopPasteSPICEOffersTextAndPressesChord(t *testing.T) {
	remote := &spiceClipboardDesktop{fileDesktop: newFileDesktop()}
	local := "本地粘贴"
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardText:    func() (string, error) { return local, nil },
		SetClipboardText: func(text string) error { local = text; return nil },
	})
	view := session.desk
	state.syncDesktopSharing(view)

	state.desktopKey(session, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
	if got := remote.typedTexts(); len(got) != 0 {
		t.Fatalf("SPICE paste typed %q", got)
	}
	if got := remote.sentTexts(); !slices.Equal(got, []string{local}) {
		t.Fatalf("SPICE paste offered %q, want %q", got, local)
	}
	if !remote.pasted() {
		t.Fatal("SPICE paste did not press Ctrl+V on the remote")
	}

	// A copy made in the guest is what the next paste gives: the local text it
	// became is not offered back over it (#3618).
	remote.mu.Lock()
	remote.copied = "远端复制"
	remote.mu.Unlock()
	state.pumpDesktop(session)
	if local != "远端复制" {
		t.Fatalf("local clipboard = %q, want the remote copy", local)
	}
	offered := len(remote.sentTexts())
	remote.keys = nil
	state.desktopKey(session, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
	if got := remote.sentTexts()[offered:]; len(got) != 0 || !remote.pasted() {
		t.Fatalf("paste after a guest copy offered %q, pasted=%v; want Ctrl+V alone", got, remote.pasted())
	}

	// With sharing off the paste stays inside the guest.
	local = "new local copy"
	view.clipboard = false
	state.syncDesktopSharing(view)
	offered = len(remote.sentTexts())
	remote.keys = nil
	state.desktopKey(session, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
	if got := remote.sentTexts()[offered:]; len(got) != 0 || !remote.pasted() {
		t.Fatalf("paste with sharing off offered %q, pasted=%v; want Ctrl+V alone", got, remote.pasted())
	}
}
