package workbench

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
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

type guestTestSession struct {
	desktop.Session
	recording   *fileDesktop
	permissions chan context.Context
	release     chan struct{}
}

func (g *guestTestSession) Info() desktop.Info               { return desktop.Info{Protocol: "SPICE"} }
func (g *guestTestSession) SendKey(k desktop.KeyEvent) error { return g.recording.SendKey(k) }
func (g *guestTestSession) SetClipboard(text string) error   { return g.recording.SetClipboard(text) }
func (g *guestTestSession) OfferPasteFiles(ctx context.Context, paths []string) error {
	g.permissions <- ctx
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (g *guestTestSession) SendDroppedFiles(ctx context.Context, paths []string, progress func(desktop.FileProgress)) (int, error) {
	g.permissions <- ctx
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestDesktopSPICEFilePermission(t *testing.T) {
	recording := newFileDesktop()
	guest := &guestTestSession{Session: recording, recording: recording, permissions: make(chan context.Context, 4), release: make(chan struct{})}
	paths := copiedFiles(t, "selected.txt")
	text := paths[0]
	state, session := fileDesktopState(t, guest, true, Options{
		ClipboardText: func() (string, error) { return text, nil },
		ClipboardFiles: func() ([]string, error) {
			if paths == nil {
				return nil, app.ErrNoFiles
			}
			return paths, nil
		},
	})
	state.options.ClipboardSequence = nil
	view := session.desk
	state.syncDesktopSharing(view)
	state.syncClipboard(view)
	if len(recording.sentTexts()) != 0 || len(guest.permissions) != 0 {
		t.Fatal("focus alone exposed clipboard files or paths")
	}
	next := func() context.Context {
		t.Helper()
		select {
		case ctx := <-guest.permissions:
			return ctx
		case <-time.After(3 * time.Second):
			t.Fatal("no guest operation")
			return nil
		}
	}
	paste := func() { state.desktopKey(session, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl}) }
	paste()
	first := next()
	state.windowInactive = true
	state.syncDesktopSharing(view)
	if first.Err() == nil || recording.pasted() {
		t.Fatal("background guest retained a pending paste")
	}
	state.windowInactive = false
	state.syncDesktopSharing(view)
	paste()
	second := next()
	close(guest.release)
	waitUntil(t, state, "paste after preparing files", recording.pasted)
	state.ClipboardChanged()
	state.pumpDesktop(session)
	if second.Err() == nil {
		t.Fatal("clipboard replacement left guest access live")
	}
	state.dropDesktopFiles(view, paths)
	drop := next()
	state.setDesktopClipboard(view, false)
	if drop.Err() == nil {
		t.Fatal("sharing disabled while upload kept running")
	}
	state.setDesktopClipboard(view, true)
	paths = nil
	text = "中文"
	paste()
	if got := recording.sentTexts(); !slices.Equal(got, []string{text}) || !recording.pasted() {
		t.Fatalf("text fallback after files: %v", got)
	}
}
