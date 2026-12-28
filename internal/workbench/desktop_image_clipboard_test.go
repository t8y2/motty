package workbench

import (
	"bytes"
	"crypto/sha256"
	"testing"

	"motty/internal/desktop"

	"github.com/vivaui/viva/app"
)

// A picture copied on the server is put on this computer's clipboard once, is
// not offered back to the server, and a later local copy is still offered.
func TestDesktopRemoteImageReachesTheLocalClipboard(t *testing.T) {
	remote := newFileDesktop()
	png := []byte("\x89PNG\r\n\x1a\nremote screenshot")
	var localImage []byte
	var written [][]byte
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardImagePNG: func() ([]byte, error) {
			if localImage == nil {
				return nil, app.ErrNoImage
			}
			return localImage, nil
		},
		SetClipboardImage: func(data []byte) error {
			written = append(written, append([]byte(nil), data...))
			localImage = append([]byte(nil), data...)
			return nil
		},
	})

	remote.deliverImage(png)
	state.pumpDesktop(session)
	if len(written) != 1 || !bytes.Equal(written[0], png) {
		t.Fatalf("local clipboard received %q, want the remote picture", written)
	}
	if got, want := session.desk.sentImage, imageDigest(sha256.Sum256(png)); got != want {
		t.Fatalf("sentImage = %x, want the remote picture digest", got)
	}
	if got := session.desk.sentClip; got != "" {
		t.Fatalf("sentClip = %q, want empty after a remote picture", got)
	}
	state.pumpDesktop(session)
	if len(written) != 1 {
		t.Fatalf("the remote picture was written %d times", len(written))
	}

	// The system clipboard watcher sees the picture this side wrote: it is not
	// offered back to the server.
	state.ClipboardChanged()
	state.Wake()
	if got := remote.offeredImages(); len(got) != 0 {
		t.Fatalf("the server received its own picture back: %q", got)
	}

	// A new local picture is still offered.
	other := []byte("\x89PNG\r\n\x1a\nlocal picture")
	localImage = other
	state.ClipboardChanged()
	state.Wake()
	if got := remote.offeredImages(); len(got) != 1 || !bytes.Equal(got[0], other) {
		t.Fatalf("the server received %q, want the new local picture", got)
	}
}

// A remote picture is not written when the host does not share its clipboard
// or the desktop is not in front, and what arrived meanwhile is dropped.
func TestDesktopRemoteImageNeedsClipboardSharing(t *testing.T) {
	t.Run("host shares nothing", func(t *testing.T) {
		remote := newFileDesktop()
		var written [][]byte
		state, session := fileDesktopState(t, remote, false, Options{
			SetClipboardImage: func(data []byte) error {
				written = append(written, append([]byte(nil), data...))
				return nil
			},
		})
		remote.deliverImage([]byte("\x89PNG\r\n\x1a\npicture"))
		state.pumpDesktop(session)
		if len(written) != 0 {
			t.Fatalf("a host without clipboard sharing wrote %q", written)
		}
		if _, ok := remote.RemoteClipboardImage(); ok {
			t.Fatal("the picture stayed queued after it was refused")
		}
	})
	t.Run("window inactive", func(t *testing.T) {
		remote := newFileDesktop()
		var written [][]byte
		state, session := fileDesktopState(t, remote, true, Options{
			SetClipboardImage: func(data []byte) error {
				written = append(written, append([]byte(nil), data...))
				return nil
			},
		})
		state.windowInactive = true
		remote.deliverImage([]byte("\x89PNG\r\n\x1a\npicture"))
		state.pumpDesktop(session)
		if len(written) != 0 {
			t.Fatalf("an inactive window wrote %q", written)
		}
		if _, ok := remote.RemoteClipboardImage(); ok {
			t.Fatal("the picture stayed queued while the window was inactive")
		}
	})
}

// A picture the server announced while the desktop had the keyboard still
// reaches the local clipboard when the window loses focus before it arrives. A
// picture announced after the window was already unfocused, or after a local
// copy, does not.
func TestDesktopRemoteImageInFlightCrossesFocusLoss(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nremote screenshot")
	for _, mode := range []string{"in flight", "announced after blur", "local copy while away", "tab left"} {
		t.Run(mode, func(t *testing.T) {
			remote := newConfirmedDesktop()
			var written [][]byte
			state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
				SetClipboardImage: func(data []byte) error {
					written = append(written, append([]byte(nil), data...))
					return nil
				},
			})
			session.desk.session = remote
			window := state.WindowConfig(app.Config{})
			window.OnActivate()
			state.Wake()
			remote.status.Version = 5
			switch mode {
			case "in flight":
				remote.status.Version++
				window.OnDeactivate()
				remote.deliverImage(png)
				state.pumpDesktop(session)
			case "announced after blur":
				window.OnDeactivate()
				remote.status.Version++
				remote.deliverImage(png)
				state.pumpDesktop(session)
			case "local copy while away":
				remote.status.Version++
				window.OnDeactivate()
				state.ClipboardChanged()
				remote.deliverImage(png)
				state.pumpDesktop(session)
			case "tab left":
				remote.status.Version++
				state.activeSessionID++
				state.pumpDesktop(session)
				remote.deliverImage(png)
				state.pumpDesktop(session)
				state.activeSessionID--
			}
			want := mode == "in flight"
			if want {
				if len(written) != 1 || !bytes.Equal(written[0], png) {
					t.Fatalf("written = %q, want the in-flight picture once", written)
				}
				if got, expected := session.desk.sentImage, imageDigest(sha256.Sum256(png)); got != expected {
					t.Fatalf("sentImage = %x, want the remote picture digest", got)
				}
				state.ClipboardChanged()
				state.Wake()
				if got := remote.offeredImages(); len(got) != 0 {
					t.Fatalf("the server received its own picture back: %q", got)
				}
			} else if len(written) != 0 {
				t.Fatalf("a picture that should be dropped was written: %q", written)
			}
			if _, ok := remote.RemoteClipboardImage(); ok {
				t.Fatal("the picture stayed queued")
			}
			if state.windowInactive {
				window.OnActivate()
				state.Wake()
			}
		})
	}
}

// A clipboard that offers text and a picture arrives as its text, as the local
// clipboard prefers text over a picture too.
func TestDesktopRemoteTextWinsOverPicture(t *testing.T) {
	remote := newConfirmedDesktop()
	var text string
	var images [][]byte
	state, session := fileDesktopState(t, remote.fileDesktop, true, Options{
		SetClipboardText: func(value string) error { text = value; return nil },
		SetClipboardImage: func(data []byte) error {
			images = append(images, append([]byte(nil), data...))
			return nil
		},
	})
	session.desk.session = remote
	remote.remoteCopy("hello")
	remote.deliverImage([]byte("\x89PNG\r\n\x1a\npicture"))
	state.pumpDesktop(session)
	if text != "hello" || len(images) != 0 {
		t.Fatalf("text = %q, images = %q; want text only", text, images)
	}
	if _, ok := remote.RemoteClipboardImage(); ok {
		t.Fatal("the picture stayed queued after text was taken")
	}
}

// A session that takes pictures from the remote clipboard satisfies the
// receiver interface the workbench asks for.
var _ desktop.ImageReceiver = (*fileDesktop)(nil)
