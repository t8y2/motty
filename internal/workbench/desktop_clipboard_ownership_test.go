package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/desktop"
)

// A native paste event carries local text even when the most recent copy was
// a screenshot on the server. The event itself is not a clipboard change.
func TestRDPNativePasteKeepsRemoteScreenshot(t *testing.T) {
	state, session, remote := confirmingDesktopState(t, true)
	before := len(remote.sentTexts())
	remote.text = "stale local text"
	remote.status = desktop.ClipboardOfferStatus{Ready: true, Remote: true, RemoteVersion: 1}
	state.Wake()

	state.runMenuAction(shortcutPaste)
	desktopClipboardChord(state, "v", true)
	state.desktopText(session.ID, pasteEvent(app.TextPaste, remote.text))
	if texts := remote.sentTexts(); len(texts) != before {
		t.Fatalf("old local text replaced the screenshot: %q", texts)
	}
	remote.checkChords(t, "vvv")
}

type receivingTextDesktop struct {
	*confirmingDesktop
	incoming string
}

func TestRDPClipboardDelayedWriteNotificationKeepsNewScreenshot(t *testing.T) {
	state, session, remote := confirmingDesktopState(t, true)
	session.desk.session = &receivingTextDesktop{confirmingDesktop: remote, incoming: "old text"}
	state.options.SetClipboardText = func(value string) error {
		remote.text = value
		return nil
	}
	remote.status = desktop.ClipboardOfferStatus{Ready: true, Remote: true, RemoteVersion: 1}
	state.Wake()
	// The server copied an image before the OS notified us about "old text".
	remote.status.RemoteVersion++
	state.ClipboardChanged()
	// The user may paste before the next wake processes the notification.
	desktopClipboardChord(state, "v", true)
	state.Wake()
	if texts := remote.sentTexts(); len(texts) != 0 {
		t.Fatalf("our own delayed notification overwrote the screenshot: %q", texts)
	}
	desktopClipboardChord(state, "v", true)
	remote.checkChords(t, "vv")
}

func (remote *receivingTextDesktop) RemoteClipboard() (string, bool) {
	text := remote.incoming
	remote.incoming = ""
	return text, text != ""
}

func TestRDPRecopiedTextSupersedesRemoteScreenshot(t *testing.T) {
	state, session, remote := confirmingDesktopState(t, true)
	before := len(remote.sentTexts())
	const text = "copied again"
	session.desk.session = &receivingTextDesktop{confirmingDesktop: remote, incoming: text}
	state.options.SetClipboardText = func(value string) error {
		remote.text = value
		return nil
	}
	remote.status = desktop.ClipboardOfferStatus{Ready: true, Remote: true, RemoteVersion: 1}
	state.Wake()
	if remote.text != text {
		t.Fatalf("remote text was not written locally: %q", remote.text)
	}
	state.ClipboardChanged() // notification for our own write
	state.Wake()
	if texts := remote.sentTexts(); len(texts) != before {
		t.Fatalf("echoed the remote copy: %q", texts)
	}

	remote.status = desktop.ClipboardOfferStatus{Ready: true, Remote: true, RemoteVersion: 2}
	state.Wake()             // the new remote screenshot has no text to deliver
	state.ClipboardChanged() // user copies the same words locally
	state.Wake()
	desktopClipboardChord(state, "v", true)
	if texts := remote.sentTexts(); len(texts) != before+1 || texts[before] != text {
		t.Fatalf("expected one new offer of %q, got %q", text, texts)
	}
	remote.checkChords(t, "")
	remote.status.Pending, remote.status.Accepted = false, true
	state.Wake()
	remote.checkChords(t, "v")
}
