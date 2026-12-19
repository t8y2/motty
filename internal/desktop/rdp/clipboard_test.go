package rdp

import (
	"context"
	"errors"
	"strings"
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

func TestOversizedClipboardTextIsRejectedBeforeTyping(t *testing.T) {
	// No client installed: typing even one character would panic.
	session := &Session{}
	if err := session.SendText(strings.Repeat("字", desktop.MaxRDPTypedRunes+1)); err == nil {
		t.Fatal("oversized text was accepted")
	}
}

func TestCancelledFilePreparationDoesNotReachTheClient(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	session := &Session{sharing: true}
	if _, err := session.SetClipboardFilesContext(ctx, []string{"old.txt"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled file offer = %v", err)
	}
}

func TestOnlyUnclaimedClipboardFilesAreDiscarded(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Session)
	}{
		{"new copy", func(s *Session) { s.beginRemoteCopy(true, false) }},
		{"invalidated", func(s *Session) { s.InvalidateClipboardReads() }},
		{"paused", func(s *Session) { s.PauseClipboardSharing(42) }},
		{"disabled", func(s *Session) { s.SetClipboardSharing(false) }},
		{"closed", func(s *Session) { s.finish(nil) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			session := &Session{
				client: &rdpcore.Client{}, sharing: true,
				done: make(chan struct{}), closeTransport: func() {},
			}
			discarded := 0
			files := rdpcore.ClipboardFiles{Discard: func() { discarded++ }}
			session.beginRemoteCopy(false, true)
			session.onClipboardFiles(files, nil)
			claimed, ok := session.RemoteFiles()
			if !ok || claimed.Discard == nil {
				t.Fatal("the window did not receive ownership of the staged files")
			}
			session.beginRemoteCopy(false, true)
			if discarded != 0 {
				t.Fatal("a file taken by the window was discarded")
			}
			session.onClipboardFiles(files, nil)
			test.change(session)
			session.InvalidateClipboardReads()
			if discarded != 1 {
				t.Fatalf("discard count = %d, want one for the unclaimed download", discarded)
			}
			session.onClipboardFiles(files, nil)
			if discarded != 2 {
				t.Fatal("a late download was not discarded")
			}
		})
	}
}

func TestClipboardInvalidationDiscardsDeliveredAndInFlightText(t *testing.T) {
	session := &Session{client: &rdpcore.Client{}, sharing: true, awaitingText: true}
	session.onClipboardText("already decoded")
	session.InvalidateClipboardReads()
	if _, ok := session.RemoteClipboard(); ok {
		t.Fatal("an invalidated clipboard still held text")
	}
	session.awaitingText = true
	session.InvalidateClipboardReads()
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

func TestClipboardFilesRecheckOwnershipWhenTakenByTheWindow(t *testing.T) {
	// The channel has already replaced its clipboard. Its update callback
	// has not yet cleared the previous session queues.
	discarded := 0
	session := &Session{
		client: &rdpcore.Client{}, sharing: true,
		remoteFiles: desktop.ReceivedFiles{Discard: func() { discarded++ }},
		hasFiles:    true, remoteFilesGeneration: 42,
		remoteFileList: desktop.ClipboardFileList{Version: 43}, hasFileList: true,
	}
	if _, ok := session.RemoteFiles(); ok {
		t.Fatal("the previous download reached the window")
	}
	if _, ok := session.RemoteFileList(); ok {
		t.Fatal("the previous file list reached the window")
	}
	session.beginRemoteCopy(true, false)
	if discarded != 1 {
		t.Fatalf("stale download discarded %d times, want once", discarded)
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
