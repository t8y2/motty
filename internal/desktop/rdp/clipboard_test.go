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
