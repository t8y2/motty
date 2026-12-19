package workbench

import (
	"errors"
	"slices"
	"testing"
	"time"

	"motty/internal/desktop"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// During the RDP handshake a successful SetClipboard only queues the offer.
// The test decides when the server accepts or rejects each format list.
type confirmingDesktop struct {
	*fileDesktop
	status  desktop.ClipboardOfferStatus
	sendErr error
	text    string
	image   []byte
}

func (remote *confirmingDesktop) ClipboardOfferStatus() desktop.ClipboardOfferStatus {
	return remote.status
}

func (remote *confirmingDesktop) InvalidateClipboardReads() {}

func (remote *confirmingDesktop) offer() {
	remote.status = desktop.ClipboardOfferStatus{
		Version: remote.status.Version + 1, Ready: remote.status.Ready, Pending: true,
	}
}

func (remote *confirmingDesktop) SetClipboard(text string) error {
	if remote.sendErr != nil {
		return remote.sendErr
	}
	remote.offer()
	return remote.fileDesktop.SetClipboard(text)
}

func (remote *confirmingDesktop) SetClipboardImage(image []byte) error {
	if remote.sendErr != nil {
		return remote.sendErr
	}
	remote.offer()
	return remote.fileDesktop.SetClipboardImage(image)
}

func confirmingDesktopState(t *testing.T, shared bool) (*State, *Session, *confirmingDesktop) {
	t.Helper()
	original := primaryModifier
	primaryModifier = gfx.ModifierControl
	t.Cleanup(func() { primaryModifier = original })
	remote := &confirmingDesktop{fileDesktop: newFileDesktop()}
	state, session := fileDesktopState(t, remote, shared, Options{
		ClipboardFiles:    func() ([]string, error) { return nil, app.ErrNoFiles },
		ClipboardText:     func() (string, error) { return remote.text, nil },
		ClipboardImagePNG: func() ([]byte, error) { return remote.image, nil },
	})
	// Opening the desktop synchronizes the clipboard once. Provide the test
	// content after connection so a later copy is observable independently.
	remote.text = "first\nsecond"
	return state, session, remote
}

// The window sends a raw key only if the shortcut was not handled. When
// another window got the Control press, only the letter carries the modifier.
func desktopClipboardChord(state *State, letter string, modifierPressedHere bool) {
	hit := state.activeTerminalFocusHit()
	modifier := gfx.KeyEvent{Target: hit, Key: gfx.KeyControlLeft, Modifiers: primaryModifier}
	if primaryModifier == gfx.ModifierMeta {
		modifier.Key = gfx.KeyMetaLeft
	}
	if modifierPressedHere {
		state.Key(modifier)
	}
	key := gfx.KeyEvent{Target: hit, Text: letter, Modifiers: primaryModifier}
	if !state.Shortcut(key).Handled {
		state.Key(key)
	}
	key.Release = true
	state.Key(key)
	state.Key(gfx.KeyEvent{Target: hit, Key: modifier.Key, Release: true})
}

func (remote *confirmingDesktop) checkChords(t *testing.T, want string) {
	t.Helper()
	var control, meta bool
	var letters string
	for _, key := range remote.keys {
		switch key.Key {
		case desktop.KeyControl:
			control = key.Down
		case desktop.KeyMeta:
			// Releasing Command before the acknowledgement must not open
			// the remote Start menu and redirect the delayed paste there.
			if meta && !key.Down && !control {
				t.Fatalf("unmasked Meta release before paste: %+v", remote.keys)
			}
			meta = key.Down
		}
		if key.Rune != 0 && key.Down {
			if !control || meta {
				t.Fatalf("letter reached RDP without Ctrl or with Meta held: %+v", remote.keys)
			}
			letters += string(key.Rune)
		}
	}
	if control || meta || letters != want || len(remote.typedTexts()) != 0 {
		t.Fatalf("want Ctrl chords %q, got keys %+v, typed %q", want, remote.keys, remote.typedTexts())
	}
}

func TestRDPPasteWaitsForFormatListAcceptance(t *testing.T) {
	for _, entry := range []string{"Ctrl+V", "Cmd+V", "Shift+Insert", "menu", "image"} {
		t.Run(entry, func(t *testing.T) {
			state, session, remote := confirmingDesktopState(t, true)
			switch entry {
			case "Shift+Insert":
				hit := state.activeTerminalFocusHit()
				state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyShiftLeft, Modifiers: gfx.ModifierShift})
				state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyInsert, Modifiers: gfx.ModifierShift})
				state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyInsert, Release: true})
				state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyShiftLeft, Release: true})
			case "menu":
				state.runMenuAction(shortcutPaste)
			case "image":
				remote.text, remote.image = "", []byte("picture")
				state.desktopText(session.ID, pasteEvent(app.TextPasteNoText, ""))
			default:
				if entry == "Cmd+V" {
					primaryModifier = gfx.ModifierMeta
				}
				desktopClipboardChord(state, "v", true)
			}
			remote.checkChords(t, "")
			if entry == "image" {
				if images := remote.offeredImages(); len(images) != 1 || !slices.Equal(images[0], remote.image) {
					t.Fatalf("offered images = %q", images)
				}
			} else if texts := remote.sentTexts(); !slices.Equal(texts, []string{remote.text}) {
				t.Fatalf("offered text = %q", texts)
			}
			remote.status.Ready = true
			state.Wake()
			remote.checkChords(t, "")
			remote.status.Accepted = true
			state.Wake()
			state.Wake()
			remote.checkChords(t, "v")
		})
	}
}

func TestRDPShiftInsertPreservesHeldShift(t *testing.T) {
	for _, timing := range []string{"ready", "delayed", "cancelled"} {
		t.Run(timing, func(t *testing.T) {
			state, session, remote := confirmingDesktopState(t, true)
			remote.status.Ready = true
			state.syncClipboard(session.desk)
			if timing == "ready" {
				remote.status.Accepted = true
			}
			hit := state.activeTerminalFocusHit()
			state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyShiftLeft, Modifiers: gfx.ModifierShift})
			state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyInsert, Modifiers: gfx.ModifierShift})
			state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyInsert, Release: true})
			if timing == "delayed" {
				remote.status.Accepted = true
				state.Wake()
			}
			state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyRight, Modifiers: gfx.ModifierShift})
			state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyRight, Release: true})
			state.Key(gfx.KeyEvent{Target: hit, Key: gfx.KeyShiftLeft, Release: true})
			remote.status.Accepted = true
			state.Wake()

			want := "v"
			if timing == "cancelled" {
				want = ""
			}
			remote.checkChords(t, want)
			var shift, selected bool
			for _, key := range remote.keys {
				switch key.Key {
				case desktop.KeyShift:
					shift = key.Down
				case desktop.KeyRight:
					if key.Down {
						selected = shift
					}
				}
				if key.Down && key.Rune == 'v' && shift {
					t.Fatalf("sent Ctrl+Shift+V: %+v", remote.keys)
				}
			}
			if !selected || shift {
				t.Fatalf("expected Shift+Right then Shift up: %+v", remote.keys)
			}
		})
	}
}

func TestRDPRejectedPasteRetriesSameText(t *testing.T) {
	state, _, remote := confirmingDesktopState(t, true)
	remote.status.Ready = true
	desktopClipboardChord(state, "v", true)
	first := remote.status.Version
	remote.status.Rejected = true
	state.Wake()
	remote.checkChords(t, "")
	desktopClipboardChord(state, "v", true)
	if remote.status.Version <= first {
		t.Fatal("second paste reused the rejected offer")
	}
	remote.checkChords(t, "")
	remote.status.Accepted = true
	state.Wake()
	remote.checkChords(t, "v")
}

func TestRDPLateAcknowledgementCannotPasteNewCopy(t *testing.T) {
	state, _, remote := confirmingDesktopState(t, true)
	remote.status.Ready = true
	desktopClipboardChord(state, "v", true)
	first := remote.status.Version
	remote.text = "replacement"
	state.ClipboardChanged()
	state.Wake()
	desktopClipboardChord(state, "v", true)
	if first == 0 || remote.status.Version <= first {
		t.Fatal("second copy did not replace the first offer")
	}
	// A reply for the first copy leaves the current offer pending.
	state.Wake()
	remote.checkChords(t, "")
	remote.status.Accepted = true
	state.Wake()
	remote.checkChords(t, "v")
}

func TestRDPPasteRespectsNewerRemoteCopy(t *testing.T) {
	state, session, remote := confirmingDesktopState(t, true)
	remote.status.Ready = true
	state.ClipboardChanged()
	state.Wake()
	remote.status.Accepted = true
	state.Wake()

	// The server has a screenshot, or its text is still on the wire. A click
	// and a paste must leave it there even though the local text is unchanged.
	remote.status = desktop.ClipboardOfferStatus{Ready: true, Remote: true}
	state.Wake()
	state.toggleCapture(session.desk)
	state.toggleCapture(session.desk)
	state.Wake()
	state.syncClipboard(session.desk)
	desktopClipboardChord(state, "v", true)
	if texts := remote.sentTexts(); !slices.Equal(texts, []string{remote.text}) {
		t.Fatalf("old local text replaced a newer remote copy: %q", texts)
	}
	remote.checkChords(t, "v")

	remote.text = "new local copy"
	state.ClipboardChanged()
	state.Wake()
	desktopClipboardChord(state, "v", true)
	if texts := remote.sentTexts(); len(texts) != 2 || texts[1] != remote.text {
		t.Fatalf("new local copy not offered: %q", texts)
	}
	remote.checkChords(t, "v")
	remote.status.Accepted = true
	state.Wake()
	remote.checkChords(t, "vv")
}

func TestRDPPasteCancelledBeforeAcceptance(t *testing.T) {
	for _, reason := range []string{"new copy", "release keyboard", "disable sharing", "timeout", "Tab", "letter"} {
		t.Run(reason, func(t *testing.T) {
			state, session, remote := confirmingDesktopState(t, true)
			remote.status.Ready = true
			desktopClipboardChord(state, "v", true)
			if remote.status.Version == 0 {
				t.Fatal("no pending offer")
			}
			remote.checkChords(t, "")
			switch reason {
			case "new copy":
				remote.text = "replacement"
				state.ClipboardChanged()
			case "release keyboard":
				state.toggleCapture(session.desk)
			case "disable sharing":
				state.toggleDesktopClipboard(session)
			case "timeout":
				session.desk.pasteDeadline = time.Now().Add(-time.Millisecond)
			case "Tab", "letter":
				key := gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Key: gfx.KeyTab}
				if reason == "letter" {
					key.Key, key.Text = gfx.KeyUnknown, "a"
				}
				state.Key(key)
				key.Release = true
				state.Key(key)
			}
			// The acknowledgement can arrive on the very wake that processes
			// the new copy or timeout. Neither it nor a later one may paste.
			before := len(remote.keys)
			remote.status.Accepted = true
			state.Wake()
			remote.status.Accepted = true
			state.Wake()
			if len(remote.keys) != before || len(remote.typedTexts()) != 0 {
				t.Fatalf("late input after %s: keys %+v, typed %q", reason, remote.keys, remote.typedTexts())
			}
		})
	}
}

func TestRDPFailedOfferDoesNotPasteOrType(t *testing.T) {
	state, session, remote := confirmingDesktopState(t, true)
	remote.status.Ready = true
	remote.sendErr = errors.New("clipboard unavailable")
	desktopClipboardChord(state, "v", true)
	state.runMenuAction(shortcutPaste)
	state.desktopText(session.ID, pasteEvent(app.TextPaste, remote.text))
	remote.text, remote.image = "", []byte("picture")
	desktopClipboardChord(state, "v", true)
	state.Wake()
	remote.checkChords(t, "")
}

func TestRDPUnsharedClipboardKeepsEditingOnRemote(t *testing.T) {
	state, session, remote := confirmingDesktopState(t, false)
	desktopClipboardChord(state, "c", false)
	desktopClipboardChord(state, "v", false)
	state.runMenuAction(shortcutPaste)
	state.desktopText(session.ID, pasteEvent(app.TextPaste, remote.text))
	primaryModifier = gfx.ModifierMeta
	desktopClipboardChord(state, "v", true)
	remote.checkChords(t, "cvvvv")
	if remote.status.Version != 0 {
		t.Fatal("offered local data while sharing was disabled")
	}
}
