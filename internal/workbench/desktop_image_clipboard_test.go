package workbench

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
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

type fileImageOffer struct {
	paths []string
	png   []byte
}

type fileImageDesktop struct {
	*fileDesktop
	bothOffers []fileImageOffer
	bothErr    error
	imageErr   error
}

func newFileImageDesktop() *fileImageDesktop {
	return &fileImageDesktop{
		fileDesktop: newFileDesktop(),
	}
}

func (s *fileImageDesktop) SetClipboardImage(png []byte) error {
	s.mu.Lock()
	err := s.imageErr
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.fileDesktop.SetClipboardImage(png)
}

func (s *fileImageDesktop) SetClipboardFilesWithImage(paths []string, png []byte) (desktop.FileOffer, error) {
	offer := fileImageOffer{paths: append([]string(nil), paths...), png: append([]byte(nil), png...)}
	s.mu.Lock()
	s.bothOffers = append(s.bothOffers, offer)
	err := s.bothErr
	s.mu.Unlock()
	if err != nil {
		return desktop.FileOffer{}, err
	}
	return desktop.FileOffer{Files: len(paths)}, nil
}

// When the local clipboard carries both a file path and an image (as screenshot
// tools do), both are offered together so remote file managers paste the file
// and remote chat/image apps paste the picture.
func TestDesktopClipboardOffersFilesAndImageTogether(t *testing.T) {
	paths := copiedFiles(t, "screenshot.png")
	png := []byte("\x89PNG\r\n\x1a\nscreenshot")
	remote := newFileImageDesktop()
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:      func() ([]string, error) { return paths, nil },
		ClipboardFilesImage: func() bool { return true },
		ClipboardImagePNG:   func() ([]byte, error) { return png, nil },
	})

	state.ClipboardChanged()
	state.Wake()
	waitUntil(t, state, "dual offer finished", func() bool {
		return !session.desk.files.busy() && session.desk.files.offeredKey != ""
	})
	remote.mu.Lock()
	if len(remote.bothOffers) == 0 {
		remote.mu.Unlock()
		t.Fatal("expected at least one dual offer")
	}
	got := remote.bothOffers[len(remote.bothOffers)-1]
	beforeRepeat := len(remote.bothOffers)
	remote.mu.Unlock()
	if len(got.paths) != 1 || got.paths[0] != paths[0] || !bytes.Equal(got.png, png) {
		t.Fatalf("offered = %+v, want paths=%v and screenshot png", got, paths)
	}
	if got := remote.offered(); len(got) != 0 {
		t.Fatalf("unexpected file-only offer: %v", got)
	}
	if got := remote.offeredImages(); len(got) != 0 {
		t.Fatalf("unexpected image-only offer: %q", got)
	}

	// Re-pasting the same dual clipboard presses Ctrl+V without re-offering.
	state.pasteDesktop(session.desk, pasteEvent(app.TextPasteNoText, ""))
	remote.mu.Lock()
	offers := len(remote.bothOffers)
	remote.mu.Unlock()
	if offers != beforeRepeat {
		t.Fatalf("dual offers after repeat paste = %d, want %d", offers, beforeRepeat)
	}

	// Replacing the image at the same file path triggers a fresh dual offer.
	png = []byte("\x89PNG\r\n\x1a\nupdated screenshot")
	state.ClipboardChanged()
	state.Wake()
	waitUntil(t, state, "second dual offer", func() bool {
		remote.mu.Lock()
		count := len(remote.bothOffers)
		remote.mu.Unlock()
		return count > beforeRepeat && !session.desk.files.busy() && session.desk.files.offeredKey != ""
	})
	remote.mu.Lock()
	second := remote.bothOffers[len(remote.bothOffers)-1]
	remote.mu.Unlock()
	if !bytes.Equal(second.png, png) {
		t.Fatalf("second dual offer image = %q, want %q", second.png, png)
	}
}

// If a server refuses a dual file+image offer (e.g. file clipboard transfer is
// unavailable), the picture is still offered alone so image pasting succeeds.
// If the fallback also fails, sentKey is cleared so later attempts retry.
func TestDesktopDualOfferFallsBackToImageOnFileError(t *testing.T) {
	paths := copiedFiles(t, "screenshot.png")
	png := []byte("\x89PNG\r\n\x1a\nscreenshot")
	remote := newFileImageDesktop()
	remote.bothErr = desktop.ErrFilesUnsupported
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:      func() ([]string, error) { return paths, nil },
		ClipboardFilesImage: func() bool { return true },
		ClipboardImagePNG:   func() ([]byte, error) { return png, nil },
	})

	state.pasteDesktop(session.desk, pasteEvent(app.TextPasteNoText, ""))
	// The remote records the image before the worker queues its result.
	// Let the window apply that result before checking the repeat-paste key.
	waitUntil(t, state, "fallback image offer processed", func() bool {
		return !session.desk.files.busy() && len(remote.offeredImages()) == 1
	})
	if got := remote.offeredImages(); !bytes.Equal(got[0], png) {
		t.Fatalf("fallback image = %q, want %q", got[0], png)
	}
	if session.desk.files.offeredKey != session.desk.files.sentKey || session.desk.files.sentKey == "" {
		t.Fatalf("offeredKey=%q sentKey=%q, want matching keys so repeated Ctrl+V pastes the fallback image",
			session.desk.files.offeredKey, session.desk.files.sentKey)
	}

	t.Run("failed fallback clears sentKey for retry", func(t *testing.T) {
		retryRemote := newFileImageDesktop()
		retryRemote.bothErr = desktop.ErrFilesUnsupported
		retryRemote.imageErr = errors.New("channel busy")
		retryState, retrySession := fileDesktopState(t, retryRemote, true, Options{
			ClipboardFiles:      func() ([]string, error) { return paths, nil },
			ClipboardFilesImage: func() bool { return true },
			ClipboardImagePNG:   func() ([]byte, error) { return png, nil },
		})

		retryState.pasteDesktop(retrySession.desk, pasteEvent(app.TextPasteNoText, ""))
		waitUntil(t, retryState, "failed fallback processed", func() bool {
			return !retrySession.desk.files.busy() && retryState.status != ""
		})
		if retrySession.desk.files.sentKey != "" {
			t.Fatalf("sentKey = %q after both dual offer and image fallback failed, want empty", retrySession.desk.files.sentKey)
		}

		// Once image offers succeed again, the next paste retries cleanly.
		retryRemote.mu.Lock()
		retryRemote.imageErr = nil
		retryRemote.mu.Unlock()
		retryState.pasteDesktop(retrySession.desk, pasteEvent(app.TextPasteNoText, ""))
		waitUntil(t, retryState, "retried fallback image offer", func() bool {
			return !retrySession.desk.files.busy() && len(retryRemote.offeredImages()) == 1
		})
	})
}

// Plain file copies without an image keep using SetClipboardFiles.
func TestDesktopFileOnlyClipboardDoesNotUseDualOffer(t *testing.T) {
	paths := copiedFiles(t, "notes.txt")
	remote := newFileImageDesktop()
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:      func() ([]string, error) { return paths, nil },
		ClipboardFilesImage: func() bool { return true },
		ClipboardImagePNG:   func() ([]byte, error) { return nil, app.ErrNoImage },
	})

	state.ClipboardChanged()
	state.Wake()
	waitForOffer(t, remote.fileDesktop)
	_ = session
	remote.mu.Lock()
	both := len(remote.bothOffers)
	remote.mu.Unlock()
	if both != 0 {
		t.Fatalf("plain file copy sent %d dual offers, want 0", both)
	}
}

// Finder advertises an icon for a file copy, but it is not a second clipboard
// offer. The same picture must still be offered when it is copied on its own.
func TestDesktopFileCopyDoesNotOfferFinderIcon(t *testing.T) {
	paths := copiedFiles(t, "report.txt")
	icon := []byte("\x89PNG\r\n\x1a\nFinder icon")
	reads := 0
	remote := newFileImageDesktop()
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:      func() ([]string, error) { return paths, nil },
		ClipboardFilesImage: func() bool { return false },
		ClipboardText:       func() (string, error) { return "", nil },
		ClipboardImagePNG: func() ([]byte, error) {
			reads++
			return icon, nil
		},
	})
	state.options.ClipboardSequence = func() uint32 { return 1 }
	state.clipboardImageCache = desktopClipboardImageCache{}
	reads = 0

	state.ClipboardChanged()
	state.Wake()
	waitUntil(t, state, "file-only offer", func() bool {
		return !session.desk.files.busy() && session.desk.files.offeredKey != ""
	})
	got := remote.offered()
	if len(got) == 0 {
		t.Fatal("no file offer")
	}
	for _, pathsOffered := range got {
		if len(pathsOffered) != 1 || pathsOffered[0] != paths[0] {
			t.Fatalf("file offers = %v, want %v", got, paths)
		}
	}
	if reads != 0 {
		t.Fatalf("read Finder's icon %d times, want none", reads)
	}
	beforePaste := len(got)
	state.pasteDesktop(session.desk, pasteEvent(app.TextPasteNoText, ""))
	state.syncClipboardFiles(session.desk)
	if got := remote.offered(); len(got) != beforePaste {
		t.Fatalf("repeated paste re-offered files: %v", got)
	}
	remote.mu.Lock()
	both := len(remote.bothOffers)
	remote.mu.Unlock()
	if both != 0 || len(remote.offeredImages()) != 0 || reads != 0 {
		t.Fatalf("file copy offered icon: dual=%d image=%q reads=%d", both, remote.offeredImages(), reads)
	}

	state.dropDesktopFiles(session.desk, copiedFiles(t, "other.txt"))
	if reads != 0 || session.desk.sentImage != (imageDigest{}) {
		t.Fatalf("file drop read the icon: reads=%d sentImage=%x", reads, session.desk.sentImage)
	}
	state.syncClipboardImage(session.desk)
	if got := remote.offeredImages(); reads != 1 || len(got) != 1 || !bytes.Equal(got[0], icon) {
		t.Fatalf("standalone image = %q after %d reads, want %q", got, reads, icon)
	}
}

func TestDesktopClipboardImageCacheRetainsOnlyStableReads(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "success"},
		{name: "no image", err: app.ErrNoImage},
		{name: "too large", err: app.ErrTooLarge},
		{name: "wrapped no image", err: fmt.Errorf("read: %w", app.ErrNoImage)},
		{name: "wrapped too large", err: fmt.Errorf("read: %w", app.ErrTooLarge)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			state, _ := fileDesktopState(t, newFileImageDesktop(), true, Options{
				ClipboardImagePNG: func() ([]byte, error) { reads++; return nil, tc.err },
			})
			state.options.ClipboardSequence = func() uint32 { return 1 }
			state.clipboardImageCache = desktopClipboardImageCache{}
			reads = 0
			for range 2 {
				if png, _, ok := state.cachedClipboardImage(); ok || len(png) != 0 {
					t.Fatalf("cached image = %q, %t; want none", png, ok)
				}
			}
			if reads != 1 || !state.clipboardImageCache.valid {
				t.Fatalf("stable result read %d times, cache valid=%t", reads, state.clipboardImageCache.valid)
			}
		})
	}

	t.Run("temporary error retries and can recover at the same revision", func(t *testing.T) {
		reads := 0
		readErr := errors.New("clipboard temporarily locked")
		png := []byte("\x89PNG\r\n\x1a\nrecovered")
		state, _ := fileDesktopState(t, newFileImageDesktop(), true, Options{
			ClipboardImagePNG: func() ([]byte, error) {
				reads++
				if readErr != nil {
					return nil, readErr
				}
				return png, nil
			},
		})
		state.options.ClipboardSequence = func() uint32 { return 1 }
		state.clipboardImageCache = desktopClipboardImageCache{}
		reads = 0
		for range 2 {
			if got, _, ok := state.cachedClipboardImage(); ok || len(got) != 0 || state.clipboardImageCache.valid {
				t.Fatalf("temporary failure cached: image=%q ok=%t cache valid=%t", got, ok, state.clipboardImageCache.valid)
			}
		}
		if reads != 2 {
			t.Fatalf("temporary failure read %d times, want 2", reads)
		}
		readErr = nil
		for range 2 {
			got, digest, ok := state.cachedClipboardImage()
			if !ok || !bytes.Equal(got, png) || digest != imageDigest(sha256.Sum256(png)) {
				t.Fatalf("recovered image = %q, %x, %t", got, digest, ok)
			}
		}
		if reads != 3 || !state.clipboardImageCache.valid {
			t.Fatalf("recovered result read %d times, cache valid=%t", reads, state.clipboardImageCache.valid)
		}
	})
}

// Dropping files onto a dual-format clipboard reads the local image at most once.
func TestDesktopDropFilesReadsClipboardImageOnce(t *testing.T) {
	paths := copiedFiles(t, "screenshot.png")
	png := []byte("\x89PNG\r\n\x1a\nscreenshot")
	reads := 0
	remote := newFileImageDesktop()
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardText:       func() (string, error) { return "", nil },
		ClipboardFiles:      func() ([]string, error) { return paths, nil },
		ClipboardFilesImage: func() bool { return true },
		ClipboardImagePNG: func() ([]byte, error) {
			reads++
			return png, nil
		},
	})

	state.options.ClipboardSequence = func() uint32 { return 1 }
	state.clipboardImageCache = desktopClipboardImageCache{}
	reads = 0
	state.dropDesktopFiles(session.desk, paths)
	if reads != 1 {
		t.Fatalf("ClipboardImagePNG called %d times on drop, want 1", reads)
	}
	// A second drop at the same clipboard revision reuses the cached image.
	state.dropDesktopFiles(session.desk, paths)
	if reads != 1 {
		t.Fatalf("ClipboardImagePNG called %d times after repeated drop, want 1", reads)
	}
	if want := imageDigest(sha256.Sum256(png)); session.desk.sentImage != want {
		t.Fatalf("sentImage = %x, want %x", session.desk.sentImage, want)
	}
}

type blockingFileImageDesktop struct {
	*fileImageDesktop
	entered chan struct{}
	release chan struct{}
}

func (s *blockingFileImageDesktop) SetClipboardFilesWithImage(paths []string, png []byte) (desktop.FileOffer, error) {
	if s.entered != nil {
		select {
		case <-s.entered:
		default:
			close(s.entered)
		}
	}
	if s.release != nil {
		<-s.release
	}
	return s.fileImageDesktop.SetClipboardFilesWithImage(paths, png)
}

// If a newer file drop is queued while a failing dual offer is in flight, the
// obsolete dual offer must not fall back to SetClipboardImage and overwrite the
// newer drop on the remote clipboard.
func TestDesktopSupersededDualOfferDoesNotFallbackOverNewerDrop(t *testing.T) {
	screenshot := copiedFiles(t, "screenshot.png")
	dropped := copiedFiles(t, "report.txt")
	png := []byte("\x89PNG\r\n\x1a\nscreenshot")
	remote := &blockingFileImageDesktop{
		fileImageDesktop: newFileImageDesktop(),
		entered:          make(chan struct{}),
		release:          make(chan struct{}),
	}
	remote.bothErr = desktop.ErrFilesUnsupported
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:      func() ([]string, error) { return screenshot, nil },
		ClipboardFilesImage: func() bool { return true },
		ClipboardImagePNG:   func() ([]byte, error) { return png, nil },
	})

	state.pasteDesktop(session.desk, pasteEvent(app.TextPasteNoText, ""))
	<-remote.entered
	state.dropDesktopFiles(session.desk, dropped)
	close(remote.release)

	waitUntil(t, state, "superseded drop finished", func() bool {
		return !session.desk.files.busy() && len(remote.offered()) == 1
	})
	if got := remote.offeredImages(); len(got) != 0 {
		t.Fatalf("superseded dual offer fell back to image: %q", got)
	}
	if got := remote.offered(); len(got) != 1 || got[0][0] != dropped[0] {
		t.Fatalf("remote files = %v, want dropped %v", got, dropped)
	}
}

// Repeated clipboard syncs for the same clipboard revision reuse the cached
// PNG instead of re-reading and re-encoding CF_DIB on every pointer-down, while
// still re-offering on file metadata changes and invalidating on sequence or
// generation updates.
func TestDesktopDualOfferReusesCachedImageForSameRevision(t *testing.T) {
	paths := copiedFiles(t, "screenshot.png")
	png := []byte("\x89PNG\r\n\x1a\nfirst")
	sequence := uint32(1)
	reads := 0
	remote := newFileImageDesktop()
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardFiles:      func() ([]string, error) { return paths, nil },
		ClipboardFilesImage: func() bool { return true },
		ClipboardImagePNG: func() ([]byte, error) {
			reads++
			return png, nil
		},
	})
	state.options.ClipboardSequence = func() uint32 { return sequence }
	state.clipboardImageCache = desktopClipboardImageCache{}
	reads = 0

	// First sync reads and caches the image.
	state.syncClipboardFiles(session.desk)
	waitUntil(t, state, "first dual offer", func() bool {
		return !session.desk.files.busy() && session.desk.files.offeredKey != ""
	})
	if reads != 1 {
		t.Fatalf("reads after first sync = %d, want 1", reads)
	}

	// Repeated syncs at the same revision reuse the cached image.
	state.syncClipboardFiles(session.desk)
	state.syncClipboardFiles(session.desk)
	if reads != 1 {
		t.Fatalf("reads after repeated syncs at same revision = %d, want 1", reads)
	}

	// Updating file metadata at the same revision re-offers using cached PNG.
	if err := os.WriteFile(paths[0], []byte("screenshot-modified-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	beforeMeta := len(remote.bothOffers)
	remote.mu.Unlock()
	state.syncClipboardFiles(session.desk)
	waitUntil(t, state, "metadata refresh offer", func() bool {
		remote.mu.Lock()
		count := len(remote.bothOffers)
		remote.mu.Unlock()
		return count > beforeMeta && !session.desk.files.busy()
	})
	if reads != 1 {
		t.Fatalf("reads after file metadata change = %d, want 1", reads)
	}

	// Changing the system clipboard sequence invalidates the cache and re-offers
	// the new image at the same path.
	png = []byte("\x89PNG\r\n\x1a\nsecond")
	sequence++
	remote.mu.Lock()
	beforeSeq := len(remote.bothOffers)
	remote.mu.Unlock()
	state.syncClipboardFiles(session.desk)
	waitUntil(t, state, "sequence change offer", func() bool {
		remote.mu.Lock()
		count := len(remote.bothOffers)
		remote.mu.Unlock()
		return count > beforeSeq && !session.desk.files.busy()
	})
	if reads != 2 {
		t.Fatalf("reads after sequence change = %d, want 2", reads)
	}
	remote.mu.Lock()
	last := remote.bothOffers[len(remote.bothOffers)-1]
	remote.mu.Unlock()
	if !bytes.Equal(last.png, png) {
		t.Fatalf("offer after sequence change = %q, want %q", last.png, png)
	}

	// Without either a watcher generation or an OS sequence number, never
	// serve a cached image that could be stale.
	state.clipboardGeneration.Store(0)
	state.options.ClipboardSequence = nil
	state.clipboardImageCache = desktopClipboardImageCache{}
	reads = 0
	gotPNG, _, ok := state.cachedClipboardImage()
	if !ok || !bytes.Equal(gotPNG, png) || reads != 1 {
		t.Fatalf("first unrevisioned read: ok=%v reads=%d png=%q", ok, reads, gotPNG)
	}
	png = []byte("\x89PNG\r\n\x1a\nthird")
	gotPNG, _, ok = state.cachedClipboardImage()
	if !ok || !bytes.Equal(gotPNG, png) || reads != 2 {
		t.Fatalf("second unrevisioned read: ok=%v reads=%d png=%q, want fresh %q", ok, reads, gotPNG, png)
	}
}
