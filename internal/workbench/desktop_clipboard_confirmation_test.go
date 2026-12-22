package workbench

import (
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/desktop"
)

// confirmedDesktop follows the RDP clipboard channel's offer state: an offer
// waits for the server's response, and a copy on the remote side replaces it.
type confirmedDesktop struct {
	*fileDesktop
	status     desktop.ClipboardOfferStatus
	remoteText string
	hasRemote  bool
}

func (s *confirmedDesktop) SetClipboard(text string) error {
	s.status.Version++
	s.status.Pending, s.status.Accepted, s.status.Rejected = true, false, false
	return s.fileDesktop.SetClipboard(text)
}

func (s *confirmedDesktop) ClipboardOfferStatus() desktop.ClipboardOfferStatus { return s.status }
func (s *confirmedDesktop) InvalidateClipboardReads()                          {}

func (s *confirmedDesktop) answer(accepted bool) {
	s.status.Pending, s.status.Accepted, s.status.Rejected = false, accepted, !accepted
}

// remoteCopy is the server's format list for text copied on the remote, then
// the text it answers with.
func (s *confirmedDesktop) remoteCopy(text string) {
	s.status.Version++
	s.status.Pending, s.status.Accepted, s.status.Rejected = false, false, false
	s.remoteText, s.hasRemote = text, true
}

func (s *confirmedDesktop) RemoteClipboard() (string, bool) {
	text, ok := s.remoteText, s.hasRemote
	s.remoteText, s.hasRemote = "", false
	return text, ok
}

func newConfirmedDesktop() *confirmedDesktop {
	return &confirmedDesktop{fileDesktop: newFileDesktop(), status: desktop.ClipboardOfferStatus{Ready: true}}
}

func TestDesktopPasteWaitsForConfirmationAndCancelsObsoleteCopy(t *testing.T) {
	remote := newConfirmedDesktop()
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{})
	session.desk.session = remote
	view := session.desk
	state.syncDesktopSharing(view)
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: "copy"})
	if remote.pasted() {
		t.Fatal("paste preceded format confirmation")
	}
	remote.answer(true)
	state.finishDesktopPaste(view)
	if !remote.pasted() {
		t.Fatal("confirmed copy was not pasted")
	}
	remote.keys = nil
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: "next"})
	state.ClipboardChanged()
	remote.answer(true)
	state.finishDesktopPaste(view)
	if remote.pasted() {
		t.Fatal("old confirmation pasted after local clipboard changed")
	}
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: "timeout"})
	view.pasteDeadline = time.Now().Add(-time.Second)
	state.finishDesktopPaste(view)
	if remote.pasted() {
		t.Fatal("expired paste executed")
	}
}

// What the remote copies or cuts is what a paste there gives: Ctrl+V must not
// offer this computer's clipboard over it (#3618).
func TestDesktopPasteKeepsTheRemoteCopy(t *testing.T) {
	remote := newConfirmedDesktop()
	local := "abc"
	var state *State
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
		ClipboardText:    func() (string, error) { return local, nil },
		SetClipboardText: func(text string) error { local = text; state.ClipboardChanged(); return nil },
	})
	session.desk.session = remote
	view := session.desk
	state.syncDesktopSharing(view)
	state.offerClipboard()
	remote.answer(true)
	offered := len(remote.sentTexts())

	// The remote's text arrives on this computer, and Ctrl+V pastes there.
	remote.remoteCopy("xyz")
	state.pumpDesktop(session)
	state.offerClipboard()
	if local != "xyz" {
		t.Fatalf("local clipboard = %q, want the remote copy", local)
	}
	state.pasteDesktopFromClipboard(view)
	if got := remote.sentTexts()[offered:]; len(got) != 0 || !remote.pasted() {
		t.Fatalf("paste after a remote copy offered %q, pasted=%v; want Ctrl+V alone", got, remote.pasted())
	}

	// A copy whose text has not reached this computer yet is pasted as well,
	// not replaced by the older local clipboard.
	remote.keys = nil
	remote.remoteCopy("cut")
	remote.hasRemote = false
	state.pasteDesktopFromClipboard(view)
	if got := remote.sentTexts()[offered:]; len(got) != 0 || !remote.pasted() {
		t.Fatalf("paste before the remote text arrived offered %q, pasted=%v", got, remote.pasted())
	}

	// A new local copy is still offered and pasted once accepted.
	remote.keys = nil
	local = "new"
	state.ClipboardChanged()
	state.pasteDesktopFromClipboard(view)
	if got := remote.sentTexts(); got[len(got)-1] != "new" || remote.pasted() {
		t.Fatalf("new local copy: offered %q, pasted=%v before confirmation", got, remote.pasted())
	}
	remote.answer(true)
	state.finishDesktopPaste(view)
	if !remote.pasted() {
		t.Fatal("accepted local copy was not pasted")
	}
}

// Switching windows hands the keyboard elsewhere but leaves the remote
// clipboard alone: nothing is withdrawn from it, and the same local clipboard
// is not offered again on return (#3618). Meanwhile a local copy waits for the
// user to come back (#3562).
func TestDesktopFocusChangesLeaveTheRemoteClipboard(t *testing.T) {
	remote := newConfirmedDesktop()
	local := "abc"
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
		ClipboardText: func() (string, error) { return local, nil },
	})
	session.desk.session = remote
	view := session.desk
	remote.SetClipboardSharing(true) // as the session opens for a sharing host
	state.syncDesktopSharing(view)
	state.offerClipboard()
	remote.answer(true)
	remote.remoteCopy("xyz")
	before := remote.sentTexts()

	state.windowInactive = true
	state.syncDesktopSharing(view)
	if state.ownsDesktopClipboard(view) || !remote.sharedClipboard() {
		t.Fatal("an inactive window must stop sharing without closing the channel")
	}
	local = "elsewhere"
	state.ClipboardChanged()
	state.offerClipboard()
	if got := remote.sentTexts(); !slices.Equal(got, before) {
		t.Fatalf("inactive window offered %q", got[len(before):])
	}

	local = "abc"
	state.windowInactive = false
	state.syncDesktopSharing(view)
	state.offerClipboard()
	if got := remote.sentTexts(); !slices.Equal(got, before) {
		t.Fatalf("returning to the window offered %q over the remote copy", got[len(before):])
	}

	session.desk.released = true
	local = "released"
	state.ClipboardChanged()
	state.syncDesktopSharing(view)
	state.offerClipboard()
	if got := remote.sentTexts(); !slices.Equal(got, before) {
		t.Fatalf("released desktop offered %q", got[len(before):])
	}
}
