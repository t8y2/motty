package workbench

import (
	"context"
	"slices"
	"testing"
	"time"

	"motty/internal/desktop"
)

// Copy A, then copy and paste B while A is still being prepared. A successful
// reply for A must not take the paste meant for B.
func TestDesktopPasteWaitsForTheRequestedFiles(t *testing.T) {
	remote := newFileDesktop()
	first, second := make(chan struct{}), make(chan struct{})
	remote.hold, remote.release = true, first
	var copied []string
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles: func() ([]string, error) { return copied, nil },
	})
	view := session.desk
	copied = copiedFiles(t, "a.txt")
	state.syncClipboard(view)
	waitForOffer(t, remote)

	copied = copiedFiles(t, "b.txt")
	state.pasteFiles(view)
	if got := state.clipboardLabel(view); got != state.messages.Desktop.StripClipboardPreparing {
		t.Errorf("status while preparing B = %q", got)
	}
	remote.mu.Lock()
	remote.release = second
	remote.mu.Unlock()
	close(first)
	waitForOffer(t, remote)
	state.Wake()
	if remote.pasted() || !view.preparingFiles() {
		t.Error("completion of A consumed the paste for B")
	}
	close(second)
	waitUntil(t, state, "pasting B", remote.pasted)
	if offered := remote.offered(); len(offered) != 2 || !slices.Equal(offered[1], copied) || view.files.sentKey != filesKey(copied) {
		t.Fatalf("offered %v, expected A followed by B", offered)
	}
	state.pasteFiles(view)
	if len(remote.keys) != 8 || len(remote.offered()) != 2 {
		t.Fatal("a second paste of B should reuse its offer")
	}
}

func TestDesktopFailedFileOfferCannotPasteThePreviousClipboard(t *testing.T) {
	remote := newFileDesktop()
	remote.err = desktop.ErrFilesUnsupported
	var copied []string
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles: func() ([]string, error) { return copied, nil },
		ClipboardText:  func() (string, error) { return "earlier text", nil },
	})
	view := session.desk
	state.syncClipboard(view)
	copied = copiedFiles(t, "report.txt")
	state.syncClipboard(view)
	waitForOffer(t, remote)
	waitUntil(t, state, "failed background offer", func() bool { return !view.preparingFiles() })

	if !state.pasteFiles(view) || remote.pasted() {
		t.Fatal("pasting a rejected list pressed Ctrl+V or fell through to text")
	}
	waitForOffer(t, remote)
	waitUntil(t, state, "failed paste", func() bool { return !view.preparingFiles() })
	if remote.pasted() || view.files.sentKey != "" {
		t.Fatal("rejected list was treated as a successful offer")
	}
	remote.mu.Lock()
	remote.err = nil
	remote.mu.Unlock()
	state.pasteFiles(view)
	waitUntil(t, state, "successful retry", remote.pasted)
	copied = nil
	state.syncClipboard(view)
	if len(remote.sentTexts()) != 2 {
		t.Fatal("returning to the same text after a file paste did not restore it")
	}
}

func TestDesktopFilePasteWaitsForAcceptanceAndRetriesRejection(t *testing.T) {
	state, session, remote := confirmingDesktopState(t, true)
	view := session.desk
	copied := copiedFiles(t, "report.txt")
	state.options.ClipboardFiles = func() ([]string, error) { return copied, nil }
	remote.status.Ready = true
	for offer := uint64(1); offer <= 2; offer++ {
		desktopClipboardChord(state, "v", true)
		waitForOffer(t, remote.fileDesktop)
		remote.status.Offered = offer
		waitUntil(t, state, "prepared offer", func() bool { return !view.preparingFiles() })
		remote.checkChords(t, "")
		if offer == 1 {
			remote.status.Rejected = offer
			state.Wake()
			remote.checkChords(t, "")
		}
	}
	remote.status.Accepted = remote.status.Offered
	state.Wake()
	state.Wake()
	remote.checkChords(t, "v")
}

// A late success can race cancellation when the walk has already finished.
type slowFileDesktop struct {
	*fileDesktop
	startedWalk chan context.Context
}

func (remote *slowFileDesktop) SetClipboardFilesContext(ctx context.Context, paths []string) (desktop.FileOffer, error) {
	remote.startedWalk <- ctx
	<-ctx.Done()
	return desktop.FileOffer{Files: 1}, nil
}

func TestDesktopAbandonsPendingFilePaste(t *testing.T) {
	for _, action := range []string{"copy text", "switch session", "release keyboard", "turn sharing off"} {
		t.Run(action, func(t *testing.T) {
			remote := &slowFileDesktop{fileDesktop: newFileDesktop(), startedWalk: make(chan context.Context, 1)}
			var copied []string
			state, session := fileDesktopState(t, remote, true, Options{
				ClipboardFiles: func() ([]string, error) { return copied, nil },
				ClipboardText:  func() (string, error) { return "later text", nil },
			})
			view := session.desk
			t.Cleanup(view.cancelFileOffers)
			copied = copiedFiles(t, "pending.txt")
			state.pasteFiles(view)
			var walk context.Context
			select {
			case walk = <-remote.startedWalk:
			case <-time.After(5 * time.Second):
				t.Fatal("file walk did not start")
			}
			switch action {
			case "copy text":
				copied = nil
				state.ClipboardChanged()
			case "switch session":
				state.activeSessionID = 0
			case "release keyboard":
				state.toggleCapture(view)
			case "turn sharing off":
				state.toggleDesktopClipboard(session)
			}
			waitUntil(t, state, "file walk cancellation", func() bool {
				view.files.mu.Lock()
				defer view.files.mu.Unlock()
				return !view.files.running
			})
			state.Wake()
			if walk.Err() == nil || view.preparingFiles() || view.files.sentKey != "" || remote.pasted() {
				t.Fatal("abandoned paste is still active")
			}
			if action == "copy text" && view.sentClip != "later text" {
				t.Fatal("late file result replaced the more recent text")
			}
		})
	}
}

func TestDesktopSharingRestartOnlyReoffersTheFiles(t *testing.T) {
	remote := newFileDesktop()
	remote.hold, remote.release = true, make(chan struct{})
	var copied []string
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles: func() ([]string, error) { return copied, nil },
	})
	view := session.desk
	copied = copiedFiles(t, "report.txt")
	state.pasteFiles(view)
	waitForOffer(t, remote)
	state.toggleDesktopClipboard(session)
	state.toggleDesktopClipboard(session)
	state.syncClipboard(view)
	close(remote.release)
	waitForOffer(t, remote)
	waitUntil(t, state, "new offer", func() bool { return !view.preparingFiles() })
	if remote.pasted() || view.files.sentKey != filesKey(copied) {
		t.Fatal("reopening sharing must offer the files without replaying a pending paste")
	}
}

func TestDesktopDropProtectsOnlyThePreviousClipboard(t *testing.T) {
	remote := newFileDesktop()
	image := []byte("first picture")
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:    func() ([]string, error) { return nil, nil },
		ClipboardText:     func() (string, error) { return "", nil },
		ClipboardImagePNG: func() ([]byte, error) { return image, nil },
	})
	view := session.desk
	state.dropDesktopFiles(view, copiedFiles(t, "dropped.txt"))
	waitForOffer(t, remote)
	if !state.pasteFiles(view) {
		t.Fatal("the old picture superseded the dropped file")
	}
	waitUntil(t, state, "paste of dropped file", remote.pasted)
	image = []byte("second picture")
	if state.pasteFiles(view) {
		t.Fatal("a new picture still pasted the dropped file")
	}
	state.syncClipboard(view)
	images := remote.offeredImages()
	if len(images) == 0 || !slices.Equal(images[len(images)-1], image) {
		t.Fatal("new picture was not offered")
	}
}
