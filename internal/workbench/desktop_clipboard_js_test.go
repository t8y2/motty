//go:build js && wasm

package workbench

import (
	"testing"

	"motty/internal/desktopremote"
)

func TestWebDesktopClipboardDropsCopiesWhileDisabled(t *testing.T) {
	// Keep the transport closed to exercise just the browser's local queue.
	session := &webDesktopSession{closed: true, sharing: true}
	copyText := func(text string) {
		session.handle(desktopremote.Message{Op: desktopremote.OpClipboard, Text: text})
	}
	copyText("queued")
	session.SetClipboardSharing(false)
	copyText("disabled")
	session.ShareNextClipboardCopy()
	if text, ok := session.RemoteClipboard(); ok {
		t.Fatalf("old clipboard returned after resume: %q", text)
	}
	copyText("queued while sharing")
	session.ShareNextClipboardCopy()
	if text, ok := session.RemoteClipboard(); ok {
		t.Fatalf("protection kept queued clipboard %q", text)
	}
	copyText("fresh")
	if text, ok := session.RemoteClipboard(); !ok || text != "fresh" {
		t.Fatalf("new clipboard = %q, %v", text, ok)
	}
}
