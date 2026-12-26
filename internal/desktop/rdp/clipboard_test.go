package rdp

import (
	"errors"
	"slices"
	"testing"

	"motty/internal/desktop"
	rdpcore "motty/internal/rdpcore"
)

// A session can give the remote the picture on this computer's clipboard; a host
// that shares no clipboard never sends one.
func TestSessionIsAnImageClipboard(t *testing.T) {
	var _ desktop.ImageClipboard = (*Session)(nil)
	var _ desktop.FileImageClipboard = (*Session)(nil)
	session := &Session{}
	if err := session.SetClipboardImage([]byte{1, 2, 3}); err != nil {
		t.Fatalf("an image was refused for a host that shares nothing: %v", err)
	}
	if _, err := session.SetClipboardFilesWithImage([]string{"a.png"}, []byte{1, 2, 3}); !errors.Is(err, desktop.ErrClipboardOff) {
		t.Fatalf("SetClipboardFilesWithImage error = %v, want ErrClipboardOff", err)
	}
}

// A session takes the picture the server's clipboard delivered, hands it out
// once, drops what arrived while sharing was off and forgets it when sharing is
// turned off.
func TestSessionReceivesRemoteClipboardImage(t *testing.T) {
	var _ desktop.ImageReceiver = (*Session)(nil)
	session := &Session{client: &rdpcore.Client{}, sharing: true}
	png := []byte("\x89PNG\r\n\x1a\npicture")
	session.onRemoteImage(png)
	if got, ok := session.RemoteClipboardImage(); !ok || string(got) != string(png) {
		t.Fatalf("RemoteClipboardImage = %q, %v; want the picture", got, ok)
	}
	if _, ok := session.RemoteClipboardImage(); ok {
		t.Fatal("the same picture was delivered twice")
	}
	session.onRemoteImage(png)
	session.SetClipboardSharing(false)
	if _, ok := session.RemoteClipboardImage(); ok {
		t.Fatal("a picture survived clipboard sharing being turned off")
	}
	session.onRemoteImage(png)
	if _, ok := session.RemoteClipboardImage(); ok {
		t.Fatal("a picture arrived while sharing was off")
	}
}

type recordingClipboardRequester struct{ calls []string }

func (r *recordingClipboardRequester) RequestClipboard() error {
	r.calls = append(r.calls, "text")
	return nil
}

func (r *recordingClipboardRequester) RequestClipboardImage() error {
	r.calls = append(r.calls, "image")
	return nil
}

func (r *recordingClipboardRequester) RequestClipboardFiles() error {
	r.calls = append(r.calls, "files")
	return nil
}

func (r *recordingClipboardRequester) RequestClipboardFileList() error {
	r.calls = append(r.calls, "file-list")
	return nil
}

// A remote clipboard announcement asks for one format: files, then text, then
// a picture, and nothing while the host does not share its clipboard.
func TestRemoteClipboardRequestPicksOneFormat(t *testing.T) {
	cases := []struct {
		name       string
		hasText    bool
		hasImage   bool
		hasFiles   bool
		deferFiles bool
		sharing    bool
		want       []string
	}{
		{name: "text", hasText: true, sharing: true, want: []string{"text"}},
		{name: "picture", hasImage: true, sharing: true, want: []string{"image"}},
		{name: "text over picture", hasText: true, hasImage: true, sharing: true, want: []string{"text"}},
		{name: "files over text and picture", hasText: true, hasImage: true, hasFiles: true, sharing: true, want: []string{"files"}},
		{name: "file list", hasText: true, hasImage: true, hasFiles: true, deferFiles: true, sharing: true, want: []string{"file-list"}},
		{name: "sharing off", hasText: true, hasImage: true, hasFiles: true, want: nil},
		{name: "nothing offered", sharing: true, want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := &Session{sharing: tc.sharing, opts: desktop.Options{DeferClipboardFiles: tc.deferFiles}}
			requester := &recordingClipboardRequester{}
			session.requestRemoteClipboard(requester, tc.hasText, tc.hasImage, tc.hasFiles)
			if !slices.Equal(requester.calls, tc.want) {
				t.Fatalf("requests = %v, want %v", requester.calls, tc.want)
			}
		})
	}
}

// Turning clipboard sharing on asks for the one format the server's last
// announcement named, not text and a picture together.
func TestRemoteClipboardRequestPicksOneFormatWhenSharingTurnsOn(t *testing.T) {
	cases := []struct {
		name       string
		hasText    bool
		hasImage   bool
		hasFiles   bool
		deferFiles bool
		want       []string
	}{
		{name: "text", hasText: true, want: []string{"text"}},
		{name: "picture", hasImage: true, want: []string{"image"}},
		{name: "text over picture", hasText: true, hasImage: true, want: []string{"text"}},
		{name: "files over text and picture", hasText: true, hasImage: true, hasFiles: true, want: []string{"files"}},
		{name: "file list", hasFiles: true, deferFiles: true, want: []string{"file-list"}},
		{name: "nothing announced", want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := &Session{sharing: true, opts: desktop.Options{DeferClipboardFiles: tc.deferFiles}}
			requester := &recordingClipboardRequester{}
			session.requestSharedClipboard(requester, func() (bool, bool, bool) {
				return tc.hasText, tc.hasImage, tc.hasFiles
			})
			if !slices.Equal(requester.calls, tc.want) {
				t.Fatalf("requests = %v, want %v", requester.calls, tc.want)
			}
		})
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
