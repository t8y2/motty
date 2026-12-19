package rdp

import (
	"errors"
	"testing"

	"motty/internal/desktop"
	rdpcore "motty/internal/rdpcore"
)

// A session can give the remote the picture on this computer's clipboard; a host
// that shares no clipboard never sends one.
func TestSessionIsAnImageClipboard(t *testing.T) {
	var _ desktop.ImageClipboard = (*Session)(nil)
	session := &Session{}
	if err := session.SetClipboardImage([]byte{1, 2, 3}); err != nil {
		t.Fatalf("an image was refused for a host that shares nothing: %v", err)
	}
}

func TestClipboardInvalidationDiscardsDeliveredAndInFlightText(t *testing.T) {
	session := &Session{client: &rdpcore.Client{}, sharing: true, awaitingText: true}
	session.onClipboardText("already decoded")
	session.InvalidateClipboard()
	if _, ok := session.RemoteClipboard(); ok {
		t.Fatal("an invalidated clipboard still held text")
	}
	session.awaitingText = true
	session.InvalidateClipboard()
	session.onClipboardText("late")
	if _, ok := session.RemoteClipboard(); ok {
		t.Fatal("a response that raced with invalidation delivered old text")
	}
	session.awaitingText = true
	session.onClipboardText("current")
	if text, ok := session.RemoteClipboard(); !ok || text != "current" {
		t.Fatalf("the next copy was lost: %q, %v", text, ok)
	}
}

func TestNewRemoteCopySupersedesQueuedFilesBeforeWake(t *testing.T) {
	session := &Session{client: &rdpcore.Client{}, sharing: true}
	session.beginRemoteCopy(false, true)
	session.onClipboardFiles(rdpcore.ClipboardFiles{Paths: []string{"old.txt"}}, nil)
	session.beginRemoteCopy(true, false)
	session.onClipboardText("new text")
	if _, ok := session.RemoteFiles(); ok {
		t.Fatal("an old download took priority over newer text")
	}
	if text, ok := session.RemoteClipboard(); !ok || text != "new text" {
		t.Fatalf("new remote text = %q, %v", text, ok)
	}

	session.beginRemoteCopy(false, true)
	session.onFileList([]rdpcore.ClipboardFile{{Name: "old.txt"}}, 0, nil)
	session.beginRemoteCopy(false, false) // a private format or picture
	if _, ok := session.RemoteFileList(); ok {
		t.Fatal("the window would promise a superseded file list")
	}
}

func TestRemoteFilesFromAnEarlierCopyCannotReplaceTheCurrentOne(t *testing.T) {
	session := &Session{client: &rdpcore.Client{}, sharing: true}
	session.beginRemoteCopy(false, true)
	session.onClipboardFiles(rdpcore.ClipboardFiles{Generation: 42, Paths: []string{"old.txt"}}, nil)
	session.onFileList([]rdpcore.ClipboardFile{{Name: "old.txt"}}, 42, nil)
	if _, ok := session.RemoteFiles(); ok {
		t.Fatal("a download from a previous generation was delivered")
	}
	if _, ok := session.RemoteFileList(); ok {
		t.Fatal("a previous file list was delivered")
	}
	session.onFileList([]rdpcore.ClipboardFile{{Name: "current.txt"}}, 0, nil)
	if list, ok := session.RemoteFileList(); !ok || list.Files[0].Name != "current.txt" {
		t.Fatalf("the current list was not delivered: %+v, %v", list, ok)
	}
}

func TestTranslateClipboardError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{name: "nil", err: nil, want: nil},
		{name: "not ready", err: rdpcore.ErrClipboardNotReady, want: desktop.ErrClipboardNotReady},
		{name: "clipboard off", err: rdpcore.ErrClipboardOff, want: desktop.ErrClipboardOff},
		{name: "files unsupported", err: rdpcore.ErrClipboardFilesUnsupported, want: desktop.ErrFilesUnsupported},
	}
	for _, tc := range cases {
		if got := translateClipboardError(tc.err); !errors.Is(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
