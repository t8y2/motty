package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/desktop"
)

type pausingFileDesktop struct {
	*promisingDesktop
	paused   uint64
	disabled bool
	status   desktop.ClipboardOfferStatus
}

func (remote *pausingFileDesktop) ClipboardOfferStatus() desktop.ClipboardOfferStatus {
	return remote.status
}

func (remote *pausingFileDesktop) InvalidateClipboardReads() {}

func (remote *pausingFileDesktop) PauseClipboardSharing(version uint64) {
	remote.paused = version
}

func (remote *pausingFileDesktop) SetClipboardSharing(shared bool) {
	remote.disabled = !shared
	remote.promisingDesktop.SetClipboardSharing(shared)
}

func pausedFileDesktopState(t *testing.T) (*State, *Session, *pausingFileDesktop) {
	t.Helper()
	remote := &pausingFileDesktop{promisingDesktop: newPromisingDesktop()}
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:           func() ([]string, error) { return nil, app.ErrNoFiles },
		ClipboardText:            func() (string, error) { return "", nil },
		ClipboardImagePNG:        func() ([]byte, error) { return nil, nil },
		ClipboardFilePromises:    func() bool { return true },
		SetClipboardFilePromises: func([]app.FilePromise, func()) error { return nil },
	})
	remote.status = desktop.ClipboardOfferStatus{Ready: true, Remote: true, RemoteVersion: 41}
	remote.list = desktop.ClipboardFileList{
		Version: 42,
		Files:   []desktop.FileListing{{Name: "from-remote.txt", Size: 5}},
	}
	remote.hasList = true
	state.Wake()
	if !session.desk.files.promised {
		t.Fatal("expected a file promise on the local clipboard")
	}
	// Explorer receives focus before it asks for the bytes.
	state.windowInactive = true
	state.syncTerminalFocus()
	if remote.paused != 42 || remote.disabled || state.ownsDesktopClipboard(session.desk) {
		t.Fatalf("pause = %d, disabled = %v", remote.paused, remote.disabled)
	}
	return state, session, remote
}

func TestRDPClipboardPauseRetainsOnlyPromisedFiles(t *testing.T) {
	state, session, remote := pausedFileDesktopState(t)
	state.toggleDesktopClipboard(session)
	if !remote.disabled {
		t.Fatal("explicitly disabling sharing must revoke the paused transfer")
	}
}

func TestRDPClipboardPasteAfterFilePromisePause(t *testing.T) {
	for _, test := range []struct {
		name                string
		remoteOwnsClipboard bool
	}{
		{"unchanged", true},
		{"cleared", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, session, remote := pausedFileDesktopState(t)
			// Explorer can still hold the locked file list after the server
			// clears its clipboard. Only a current remote copy can be pasted.
			remote.status.Remote = test.remoteOwnsClipboard
			state.windowInactive = false
			state.syncTerminalFocus()
			state.Wake()
			state.desktopText(session.ID, pasteEvent(app.TextPasteNoText, ""))
			if remote.pasted() != test.remoteOwnsClipboard {
				t.Fatalf("Ctrl+V sent = %v, remote owns clipboard = %v", remote.pasted(), test.remoteOwnsClipboard)
			}
		})
	}
}

func TestRDPClipboardFollowsWindowFocus(t *testing.T) {
	first, _, front := confirmingDesktopState(t, true)
	second, _, other := confirmingDesktopState(t, true)
	second.windowInactive = true
	group := &Group{members: []*State{first, second}}
	group.ClipboardChanged()
	first.Wake()
	second.Wake()
	if len(front.sentTexts()) != 1 || len(other.sentTexts()) != 0 {
		t.Fatal("the same local copy went to an inactive window")
	}

	// One window loses focus while waiting for confirmation. Switching back
	// can share the latest copy, but must never finish the old paste.
	desktopClipboardChord(first, "v", true)
	first.windowInactive = true
	first.syncTerminalFocus()
	front.status.Ready = true
	front.status.Accepted = true
	second.windowInactive = false
	second.Wake()
	if !slices.Equal(other.sentTexts(), []string{other.text}) {
		t.Fatal("newly focused window did not offer the pending local copy")
	}
	first.windowInactive = false
	second.windowInactive = true
	first.Wake()
	front.status.Accepted = true
	first.Wake()
	front.checkChords(t, "")
}

func TestRDPClipboardReadCanLoseFocus(t *testing.T) {
	state, _, remote := confirmingDesktopState(t, true)
	state.options.ClipboardText = func() (string, error) {
		state.windowInactive = true
		return "private", nil
	}
	state.ClipboardChanged()
	state.Wake()
	if len(remote.sentTexts()) != 0 {
		t.Fatal("clipboard was shared after the window lost focus during the read")
	}
}

func TestRDPInactiveDesktopCannotReplaceLocalClipboard(t *testing.T) {
	state, _, front := confirmingDesktopState(t, true)
	behind := &promisingDesktop{fileDesktop: newFileDesktop(), text: "stale", hasText: true}
	state.sessions = append(state.sessions, Session{ID: state.activeSessionID + 1, desk: newDesktopView(behind, true)})
	state.options.SetClipboardText = func(text string) error { front.text = text; return nil }
	want := front.text
	state.ClipboardChanged()
	state.Wake()
	if front.text != want || !slices.Equal(front.sentTexts(), []string{want}) || behind.hasText {
		t.Fatal("a background copy was retained, published locally or passed to another desktop")
	}
}

func TestRDPLocalNotificationDoesNotSwallowNextRemoteCopy(t *testing.T) {
	remote := newPromisingDesktop()
	var local string
	state, _ := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:   func() ([]string, error) { return nil, nil },
		ClipboardText:    func() (string, error) { return local, nil },
		SetClipboardText: func(value string) error { local = value; return nil },
	})
	remote.text, remote.hasText = "first", true
	state.Wake()
	state.ClipboardChanged() // the system noticed Motty writing "first"
	remote.text, remote.hasText = "second", true
	state.Wake()
	if local != "second" || len(remote.sentTexts()) != 0 {
		t.Fatalf("local = %q, echoed = %q", local, remote.sentTexts())
	}
}

func TestRDPClipboardTextArrivingWhileWritingFiles(t *testing.T) {
	remote := newPromisingDesktop()
	var local string
	var copied []string
	var state *State
	state, _ = fileDesktopState(t, remote, true, Options{
		ClipboardFiles: func() ([]string, error) { return copied, nil },
		ClipboardText:  func() (string, error) { return local, nil },
		SetClipboardFiles: func(paths []string) error {
			copied = paths
			state.ClipboardChanged()
			remote.text, remote.hasText = "newer", true
			return nil
		},
		SetClipboardText: func(value string) error {
			copied = nil
			local = value
			return nil
		},
	})
	remote.received = []desktop.ReceivedFiles{{Paths: copiedFiles(t, "older.txt"), Files: 1}}
	state.Wake()
	state.Wake()
	if local != "newer" || len(copied) != 0 || len(remote.offered()) != 0 {
		t.Fatalf("clipboard text = %q, files = %v, echoed = %v", local, copied, remote.offered())
	}
}

func TestRDPClipboardStatusTracksTheOffer(t *testing.T) {
	state, session, remote := confirmingDesktopState(t, false)
	view, messages := session.desk, state.messages.Desktop
	check := func(want string) {
		t.Helper()
		if got := state.clipboardLabel(view); got != want || got == "" {
			t.Fatalf("clipboard label = %q, want %q", got, want)
		}
	}
	check(messages.StripClipboardOff)
	state.toggleDesktopClipboard(session)
	check(messages.StripClipboardConnecting)
	state.Wake()
	remote.status.Ready = true
	check(messages.StripClipboardWaiting)
	remote.status.Accepted = true
	check(messages.StripClipboardReady)
	remote.text = "another copy"
	state.ClipboardChanged()
	state.Wake()
	remote.status.Rejected = true
	state.Wake()
	check(messages.StripClipboardRejected)
	remote.status = desktop.ClipboardOfferStatus{Ready: true}
	state.toggleDesktopClipboard(session)
	check(messages.StripClipboardOff)
}
