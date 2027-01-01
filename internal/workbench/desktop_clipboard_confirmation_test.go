package workbench

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
	"motty/internal/rdpcore/protocol/cliprdr"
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

// AppKit delivers Command+V as a native paste. The physical Command can
// go up before the server has accepted the clipboard format list.
func TestDesktopPasteMasksCommandBeforeConfirmation(t *testing.T) {
	remote := newConfirmedDesktop()
	state, session := fileDesktopState(t, remote, true, Options{})
	driver := desktopDriver(t, state)
	hit := hitOf(t, driver, hitTerminalList.At(int(session.ID)))
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	driver.SetClipboard("copy")
	state.options.ClipboardText = func() (string, error) { return driver.Clipboard(), nil }
	if err := driver.KeyDown(gfx.KeyMetaLeft, ""); err != nil {
		t.Fatal(err)
	}
	if handled, err := driver.Shortcut('v'); err != nil || !handled {
		t.Fatalf("Command+V handled=%v, err=%v", handled, err)
	}
	if err := driver.KeyUp(gfx.KeyMetaLeft, ""); err != nil {
		t.Fatal(err)
	}
	if !remote.status.Pending {
		t.Fatal("Command+V did not offer the clipboard")
	}
	want := []desktop.KeyEvent{
		{Key: desktop.KeyMeta, Down: true},
		{Key: desktop.KeyControl, Down: true},
		{Key: desktop.KeyMeta},
		{Key: desktop.KeyControl},
	}
	if !slices.Equal(remote.keys, want) {
		t.Fatalf("keys before confirmation = %+v, want only a masked Windows key release", remote.keys)
	}
	remote.answer(true)
	state.pumpDesktop(session)
	if !remote.pasted() {
		t.Fatalf("missing Ctrl+V after confirmation: %+v", remote.keys)
	}
}

// The macOS pasteboard watcher can report the copy after the native paste.
// A second copy, even of the same text, can also precede its notification.
func TestDesktopPasteFollowsClipboardSequence(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		notify, recopy, paste bool
	}{
		{name: "delayed notification", notify: true, paste: true},
		{name: "unreported new copy", recopy: true},
		{name: "reported new copy", notify: true, recopy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := newConfirmedDesktop()
			state, session := fileDesktopState(t, remote, true, Options{})
			sequence := uint32(1)
			state.options.ClipboardSequence = func() uint32 { return sequence }
			state.options.ClipboardText = func() (string, error) { return "copy", nil }
			state.desktopText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "copy"})
			if tc.recopy {
				sequence++
			}
			if tc.notify {
				state.ClipboardChanged()
				state.offerClipboard()
			}
			remote.answer(true)
			state.pumpDesktop(session)
			if remote.pasted() != tc.paste {
				t.Fatalf("pasted=%v, want %v", remote.pasted(), tc.paste)
			}
		})
	}
}

// A delayed notification must not invalidate the file offer that the paste
// is waiting for before it can even ask for format confirmation.
func TestDesktopPasteFilesBeforeClipboardNotification(t *testing.T) {
	remote := newConfirmedDesktop()
	state, session := fileDesktopState(t, remote, true, Options{})
	paths := copiedFiles(t, "copy.txt")
	state.options.ClipboardFiles = func() ([]string, error) { return paths, nil }
	state.options.ClipboardSequence = func() uint32 { return 1 }
	remote.hold, remote.release = true, make(chan struct{})
	state.desktopText(session.ID, app.TextEvent{Kind: app.TextPasteNoText})
	waitForOffer(t, remote.fileDesktop)
	state.ClipboardChanged()
	state.Wake()
	close(remote.release)
	waitUntil(t, state, "file offer", func() bool { return !session.desk.files.busy() })
	if !remote.pasted() || len(remote.offered()) != 1 {
		t.Fatalf("offers=%v, keys=%+v", remote.offered(), remote.keys)
	}
}

type rdpSelfEchoDesktop struct {
	*fileDesktop
	handler    *cliprdr.Handler
	remoteText string
	hasRemote  bool
	remotePNG  []byte
	hasImage   bool
	sentOffers []string
}

func newRDPSelfEchoDesktop() *rdpSelfEchoDesktop {
	d := &rdpSelfEchoDesktop{fileDesktop: newFileDesktop()}
	h := cliprdr.NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	h.OnTextData(func(text string) {
		d.remoteText, d.hasRemote = text, true
	})
	h.ProcessPDU([]byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}) // CB_MONITOR_READY
	d.handler = h
	return d
}

func (d *rdpSelfEchoDesktop) Info() desktop.Info { return desktop.Info{Protocol: "RDP"} }

func (d *rdpSelfEchoDesktop) SetClipboard(text string) error {
	d.sentOffers = append(d.sentOffers, text)
	return d.handler.SetLocalClipboard(text)
}

func (d *rdpSelfEchoDesktop) RemoteClipboard() (string, bool) {
	text, ok := d.remoteText, d.hasRemote
	d.remoteText, d.hasRemote = "", false
	return text, ok
}

func (d *rdpSelfEchoDesktop) RemoteClipboardImage() ([]byte, bool) {
	png, ok := d.remotePNG, d.hasImage
	d.remotePNG, d.hasImage = nil, false
	return png, ok
}

func (d *rdpSelfEchoDesktop) ClipboardOfferStatus() desktop.ClipboardOfferStatus {
	s := d.handler.OfferStatus()
	return desktop.ClipboardOfferStatus{
		Version: s.Version, Ready: s.Ready, Pending: s.Pending, Accepted: s.Accepted, Rejected: s.Rejected,
	}
}

func (d *rdpSelfEchoDesktop) InvalidateClipboardReads() { d.handler.InvalidateReads() }

func (d *rdpSelfEchoDesktop) pushRemoteText(text string) {
	list := make([]byte, 8+36)
	list[0] = 0x02 // CB_FORMAT_LIST
	list[4] = 36
	list[8] = 13 // CF_UNICODETEXT
	d.handler.ProcessPDU(list)
	_ = d.handler.RequestRemoteText()
	d.respondRemoteText(text)
}

func (d *rdpSelfEchoDesktop) beginRemoteText() {
	list := make([]byte, 8+36)
	list[0] = 0x02 // CB_FORMAT_LIST
	list[4] = 36
	list[8] = 13 // CF_UNICODETEXT
	d.handler.ProcessPDU(list)
	_ = d.handler.RequestRemoteText()
}

func (d *rdpSelfEchoDesktop) respondRemoteText(text string) {
	u16 := make([]byte, (len(text)+1)*2)
	for i := 0; i < len(text); i++ {
		u16[i*2] = text[i]
	}
	pdu := make([]byte, 8+len(u16))
	pdu[0], pdu[2] = 0x05, 0x01 // CB_FORMAT_DATA_RESPONSE, CB_RESPONSE_OK
	n := uint32(len(u16))
	pdu[4], pdu[5], pdu[6], pdu[7] = byte(n), byte(n>>8), byte(n>>16), byte(n>>24)
	copy(pdu[8:], u16)
	d.handler.ProcessPDU(pdu)
}

// A delayed OS clipboard notification for Motty's own remote text write must
// not cause subsequent remote copies to be dropped before offerClipboard runs.
func TestRDPClipboardSelfEchoKeepsRemoteText(t *testing.T) {
	remote := newRDPSelfEchoDesktop()
	local := "initial"
	sequence := uint32(1)
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
		ClipboardText: func() (string, error) { return local, nil },
		SetClipboardText: func(text string) error {
			local = text
			sequence++
			return nil
		},
	})
	state.options.ClipboardSequence = func() uint32 { return sequence }
	state.options.SetClipboardTextWithSequence = func(text string) (uint32, error) {
		local = text
		sequence++
		return sequence, nil
	}
	session.desk.session = remote
	view := session.desk
	state.syncDesktopSharing(view)
	state.offerClipboard()

	for _, want := range []string{"first", "second", "third"} {
		remote.pushRemoteText(want)
		state.pumpDesktop(session)
		if local != want {
			t.Fatalf("local clipboard = %q, want %q", local, want)
		}
		// Delayed WM_CLIPBOARDUPDATE for Motty's own write arrives before the next pumpDesktop.
		state.ClipboardChanged()
	}
	state.offerClipboard()

	// Outbound A->B copy must continue to work.
	local = "from-A"
	sequence++
	state.ClipboardChanged()
	state.offerClipboard()
	if got := remote.sentOffers; len(got) == 0 || got[len(got)-1] != "from-A" {
		t.Fatalf("outbound offers = %v, want trailing %q", got, "from-A")
	}
}

// A delayed OS clipboard notification for Motty's own remote text write must
// not invalidate an in-flight CB_FORMAT_DATA_RESPONSE for the next copy.
func TestRDPClipboardSelfEchoPreservesInFlightResponse(t *testing.T) {
	remote := newRDPSelfEchoDesktop()
	local := "initial"
	sequence := uint32(1)
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
		ClipboardText: func() (string, error) { return local, nil },
		SetClipboardText: func(text string) error {
			local = text
			sequence++
			return nil
		},
	})
	state.options.ClipboardSequence = func() uint32 { return sequence }
	state.options.SetClipboardTextWithSequence = func(text string) (uint32, error) {
		local = text
		sequence++
		return sequence, nil
	}
	session.desk.session = remote
	view := session.desk
	state.syncDesktopSharing(view)
	state.offerClipboard()

	remote.pushRemoteText("first")
	state.pumpDesktop(session)
	if local != "first" {
		t.Fatalf("step 1: local = %q, want %q", local, "first")
	}

	remote.beginRemoteText()
	// Delayed notification from "first" arrives while "second" is in flight.
	state.ClipboardChanged()
	state.offerClipboard()

	remote.respondRemoteText("second")
	state.pumpDesktop(session)
	if local != "second" {
		t.Fatalf("local = %q, want %q", local, "second")
	}
}

// Real local copies, missing/zero native sequences, and focus changes must
// fail closed so a stale remote copy never overwrites a local clipboard change.
func TestRDPClipboardSelfEchoFailsClosed(t *testing.T) {
	t.Run("new local sequence", func(t *testing.T) {
		remote := newRDPSelfEchoDesktop()
		local := "initial"
		sequence := uint32(1)
		state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
			ClipboardText: func() (string, error) { return local, nil },
			SetClipboardText: func(text string) error {
				local = text
				sequence++
				return nil
			},
		})
		state.options.ClipboardSequence = func() uint32 { return sequence }
		state.options.SetClipboardTextWithSequence = func(text string) (uint32, error) {
			local = text
			sequence++
			return sequence, nil
		}
		session.desk.session = remote
		view := session.desk
		state.syncDesktopSharing(view)
		state.offerClipboard()

		remote.pushRemoteText("first")
		state.pumpDesktop(session)

		// User copies locally (even before offerClipboard), advancing sequence.
		remote.beginRemoteText()
		local = "local"
		sequence++
		state.ClipboardChanged()
		state.offerClipboard()

		remote.respondRemoteText("stale-remote")
		state.pumpDesktop(session)
		if local != "local" {
			t.Fatalf("local = %q, want %q", local, "local")
		}
	})

	t.Run("zero sequence fails closed", func(t *testing.T) {
		remote := newRDPSelfEchoDesktop()
		local := "initial"
		state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
			ClipboardText: func() (string, error) { return local, nil },
			SetClipboardText: func(text string) error {
				local = text
				return nil
			},
		})
		state.options.ClipboardSequence = func() uint32 { return 0 }
		session.desk.session = remote
		view := session.desk
		state.syncDesktopSharing(view)
		state.offerClipboard()

		remote.pushRemoteText("first")
		state.pumpDesktop(session)
		remote.beginRemoteText()
		state.ClipboardChanged()
		state.offerClipboard()
		remote.respondRemoteText("second")
		state.pumpDesktop(session)
		if local != "first" {
			t.Fatalf("zero sequence unexpectedly accepted notification: local = %q", local)
		}
	})

	t.Run("focus change clears written write", func(t *testing.T) {
		remote := newRDPSelfEchoDesktop()
		local := "initial"
		sequence := uint32(1)
		state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
			ClipboardText: func() (string, error) { return local, nil },
			SetClipboardText: func(text string) error {
				local = text
				sequence++
				return nil
			},
		})
		state.options.ClipboardSequence = func() uint32 { return sequence }
		state.options.SetClipboardTextWithSequence = func(text string) (uint32, error) {
			local = text
			sequence++
			return sequence, nil
		}
		session.desk.session = remote
		view := session.desk
		state.syncDesktopSharing(view)
		state.offerClipboard()

		remote.pushRemoteText("first")
		state.pumpDesktop(session)
		state.windowInactive = true
		state.syncDesktopSharing(view)
		state.windowInactive = false
		state.syncDesktopSharing(view)
		// After focus returns, a delayed notification must not be treated as a
		// self-echo of the pre-focus write.
		remote.beginRemoteText()
		state.ClipboardChanged()
		state.offerClipboard()
		remote.respondRemoteText("second")
		state.pumpDesktop(session)
		if local != "first" {
			t.Fatalf("post-focus notification unexpectedly accepted remote copy: local = %q", local)
		}
	})
}

// A delayed notification for Motty's own remote image write must not drop or
// invalidate the next remote text copy either.
func TestRDPClipboardSelfEchoAfterRemoteImage(t *testing.T) {
	remote := newRDPSelfEchoDesktop()
	local := ""
	sequence := uint32(1)
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
		ClipboardText: func() (string, error) { return local, nil },
		SetClipboardText: func(text string) error {
			local = text
			sequence++
			return nil
		},
		SetClipboardImage: func([]byte) error {
			sequence++
			return nil
		},
	})
	state.options.ClipboardSequence = func() uint32 { return sequence }
	state.options.SetClipboardTextWithSequence = func(text string) (uint32, error) {
		local = text
		sequence++
		return sequence, nil
	}
	state.options.SetClipboardImageWithSequence = func([]byte) (uint32, error) {
		sequence++
		return sequence, nil
	}
	session.desk.session = remote
	view := session.desk
	state.syncDesktopSharing(view)
	state.offerClipboard()

	remote.remotePNG, remote.hasImage = []byte("png"), true
	state.pumpDesktop(session)

	remote.pushRemoteText("after-image")
	state.ClipboardChanged()
	state.pumpDesktop(session)
	if local != "after-image" {
		t.Fatalf("local = %q, want %q", local, "after-image")
	}
}

// A local copy that races past the native write's lock release, or whose OS
// notification is coalesced with the self-echo, must remain authoritative.
func TestRDPClipboardSelfEchoKeepsNewerLocalCopyAuthoritative(t *testing.T) {
	t.Run("local copy races before write returns", func(t *testing.T) {
		remote := newRDPSelfEchoDesktop()
		local := "initial"
		sequence := uint32(1)
		state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
			ClipboardText: func() (string, error) { return local, nil },
		})
		state.options.ClipboardSequence = func() uint32 { return sequence }
		writes := 0
		state.options.SetClipboardTextWithSequence = func(text string) (uint32, error) {
			writes++
			if writes == 1 {
				// Simulate native write completing at sequence=2, then another
				// local copy claiming sequence=3 before this call returns.
				sequence++
				written := sequence
				local = "local-winner"
				sequence++
				return written, nil
			}
			local = text
			sequence++
			return sequence, nil
		}
		session.desk.session = remote
		view := session.desk
		state.syncDesktopSharing(view)
		state.offerClipboard()

		remote.pushRemoteText("remote-first")
		state.pumpDesktop(session)

		// Coalesced single OS notification arrives while another remote copy is ready.
		state.ClipboardChanged()
		remote.pushRemoteText("stale-remote")
		state.pumpDesktop(session)
		if local != "local-winner" {
			t.Fatalf("local = %q, want %q", local, "local-winner")
		}

		// offerClipboard must treat the local copy as authoritative and offer it.
		state.offerClipboard()
		if got := remote.sentOffers; len(got) == 0 || got[len(got)-1] != "local-winner" {
			t.Fatalf("outbound offers = %v, want trailing %q", got, "local-winner")
		}
	})

	t.Run("unreported local copy before self-echo", func(t *testing.T) {
		remote := newRDPSelfEchoDesktop()
		local := "initial"
		sequence := uint32(1)
		state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
			ClipboardText: func() (string, error) { return local, nil },
		})
		state.options.ClipboardSequence = func() uint32 { return sequence }
		state.options.SetClipboardTextWithSequence = func(text string) (uint32, error) {
			local = text
			sequence++
			return sequence, nil
		}
		session.desk.session = remote
		view := session.desk
		state.syncDesktopSharing(view)
		state.offerClipboard()

		remote.pushRemoteText("remote-first")
		state.pumpDesktop(session)

		// User copies locally before the OS delivers any WM_CLIPBOARDUPDATE.
		local = "local-before-notify"
		sequence++
		remote.beginRemoteText()
		remote.respondRemoteText("stale-remote")
		state.pumpDesktop(session)
		if local != "local-before-notify" {
			t.Fatalf("local = %q, want %q", local, "local-before-notify")
		}
		state.offerClipboard()
		if got := remote.sentOffers; len(got) == 0 || got[len(got)-1] != "local-before-notify" {
			t.Fatalf("outbound offers = %v, want trailing %q", got, "local-before-notify")
		}
	})
}

// Transitioning from remote text to local copied files must not drop the file
// offer or overwrite it with a stale remote text copy, even when notifications
// are coalesced.
func TestRDPClipboardSelfEchoTextToFileTransition(t *testing.T) {
	remote := newRDPSelfEchoDesktop()
	local := "initial"
	var files []string
	sequence := uint32(1)
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
		ClipboardText:  func() (string, error) { return local, nil },
		ClipboardFiles: func() ([]string, error) { return files, nil },
	})
	state.options.ClipboardSequence = func() uint32 { return sequence }
	state.options.SetClipboardTextWithSequence = func(text string) (uint32, error) {
		local = text
		sequence++
		return sequence, nil
	}
	session.desk.session = remote
	view := session.desk
	state.syncDesktopSharing(view)
	state.offerClipboard()

	// Step 1: Remote text arrives and is written locally.
	remote.pushRemoteText("remote-text")
	state.pumpDesktop(session)
	if local != "remote-text" {
		t.Fatalf("step 1: local = %q, want %q", local, "remote-text")
	}

	// Step 2: Local user copies files (replacing the text); sequence advances
	// and the OS coalesces the self-echo with the file copy into one event.
	paths := copiedFiles(t, "report.txt")
	files = paths
	local = ""
	sequence++
	state.ClipboardChanged()

	// A stale remote text copy arriving before offerClipboard must not overwrite local files.
	remote.pushRemoteText("stale-remote-text")
	state.pumpDesktop(session)
	if len(files) != 1 || files[0] != paths[0] || local != "" {
		t.Fatalf("stale remote text crossed file copy: local=%q files=%v", local, files)
	}

	// offerClipboard must offer the copied files to the remote host.
	state.offerClipboard()
	waitUntil(t, state, "file offer", func() bool { return len(remote.offered()) == 1 })
	if got := remote.offered(); len(got) != 1 || !slices.Equal(got[0], paths) {
		t.Fatalf("offered files = %v, want %v", got, paths)
	}
}
