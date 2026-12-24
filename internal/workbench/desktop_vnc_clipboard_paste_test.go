package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

// vncClipboardDesktop is a VNC session whose clipboard is shared like a real
// server's: the test records the text offered to it and every key sent.
type vncClipboardDesktop struct {
	*fileDesktop
}

func (s *vncClipboardDesktop) Info() desktop.Info { return desktop.Info{Protocol: "VNC"} }

// VNC with clipboard sharing on pastes through the shared clipboard: the text
// is offered to the remote and the chord reaches it, instead of being typed as
// key events (which turns '_' into '-' on some servers and drops characters
// they cannot type).
func TestVNCPasteWithSharingOffersTextAndKeepsTheChord(t *testing.T) {
	const local = "_$a-b4\t中文"
	remote := &vncClipboardDesktop{fileDesktop: newFileDesktop()}
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardText: func() (string, error) { return local, nil },
	})
	view := session.desk
	state.syncDesktopSharing(view)

	target := hitTerminalList.At(int(session.ID))
	paste := gfx.KeyEvent{Target: target, Text: "v", Modifiers: gfx.ModifierControl}
	if !state.Shortcut(paste).Handled {
		t.Fatal("the shared VNC paste chord was not handled")
	}
	if got := remote.sentTexts(); !slices.Contains(got, local) {
		t.Fatalf("VNC paste offered %q, want %q", got, local)
	}
	if got := remote.typedTexts(); len(got) != 0 {
		t.Fatalf("VNC paste typed %q key by key", got)
	}
	if !remote.pasted() {
		t.Fatal("the paste chord did not reach the remote as Ctrl+V")
	}

	// Paste from the Edit menu or a text event follows the same shared route.
	remote.keys = nil
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: local})
	if got := remote.typedTexts(); len(got) != 0 {
		t.Fatalf("VNC menu paste typed %q key by key", got)
	}
	if !remote.pasted() {
		t.Fatal("VNC menu paste did not press Ctrl+V on the remote")
	}
	if got := remote.sentTexts(); len(got) != 1 {
		t.Fatalf("VNC paste offered the same clipboard %d times", len(got))
	}
}

// A macOS Screen Sharing desktop pastes with Command+V, not Ctrl+V.
type vncMacClipboardDesktop struct {
	*vncClipboardDesktop
}

func (s *vncMacClipboardDesktop) CommandPastes() bool { return true }

func TestVNCMacPasteUsesCommandV(t *testing.T) {
	const local = "_$ 中文"
	remote := &vncMacClipboardDesktop{vncClipboardDesktop: &vncClipboardDesktop{fileDesktop: newFileDesktop()}}
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardText: func() (string, error) { return local, nil },
	})
	view := session.desk
	state.syncDesktopSharing(view)
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: local})
	remote.mu.Lock()
	keys := append([]desktop.KeyEvent(nil), remote.keys...)
	remote.mu.Unlock()
	want := []desktop.KeyEvent{{Key: desktop.KeyMeta, Down: true}, {Rune: 'v', Down: true}, {Rune: 'v'}, {Key: desktop.KeyMeta}}
	if len(keys) < len(want) || !slices.Equal(keys[len(keys)-len(want):], want) {
		t.Fatalf("macOS VNC paste keys = %+v, want Command+V", keys)
	}
}
