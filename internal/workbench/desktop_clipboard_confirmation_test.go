package workbench

import (
	"github.com/vivaui/viva/app"
	"motty/internal/desktop"
	"testing"
	"time"
)

type confirmedDesktop struct {
	*fileDesktop
	status desktop.ClipboardOfferStatus
}

func (s *confirmedDesktop) ClipboardOfferStatus() desktop.ClipboardOfferStatus { return s.status }
func (s *confirmedDesktop) InvalidateClipboardReads()                          {}

func TestDesktopPasteWaitsForConfirmationAndCancelsObsoleteCopy(t *testing.T) {
	remote := &confirmedDesktop{fileDesktop: newFileDesktop(), status: desktop.ClipboardOfferStatus{Version: 1, Ready: true}}
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{})
	session.desk.session = remote
	view := session.desk
	state.syncDesktopSharing(view)
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: "copy"})
	if remote.pasted() {
		t.Fatal("paste preceded format confirmation")
	}
	remote.status.Accepted = true
	state.finishDesktopPaste(view)
	if !remote.pasted() {
		t.Fatal("confirmed copy was not pasted")
	}
	remote.keys = nil
	remote.status.Version++
	remote.status.Accepted = false
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: "next"})
	state.ClipboardChanged()
	remote.status.Accepted = true
	state.finishDesktopPaste(view)
	if remote.pasted() {
		t.Fatal("old confirmation pasted after local clipboard changed")
	}
	remote.status.Accepted = false
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: "timeout"})
	view.pasteDeadline = time.Now().Add(-time.Second)
	state.finishDesktopPaste(view)
	if remote.pasted() {
		t.Fatal("expired paste executed")
	}
}

func TestOnlyActiveWindowMayShareDesktopClipboard(t *testing.T) {
	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, true, Options{})
	state.windowInactive = true
	state.syncDesktopSharing(session.desk)
	if remote.sharedClipboard() || state.ownsDesktopClipboard(session.desk) {
		t.Fatal("visible inactive window shared clipboard")
	}
	state.windowInactive = false
	state.syncDesktopSharing(session.desk)
	if !remote.sharedClipboard() {
		t.Fatal("active desktop did not take clipboard")
	}
	session.desk.released = true
	state.syncDesktopSharing(session.desk)
	if remote.sharedClipboard() {
		t.Fatal("released desktop still shared clipboard")
	}
}
