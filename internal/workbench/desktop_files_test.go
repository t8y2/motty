package workbench

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// fileDesktop is a desktop whose protocol takes files: it records what it was
// offered, and answers as its test says. While hold is set an offer waits for
// release, as the walk of a large folder would.
type fileDesktop struct {
	*followingDesktop
	mu           sync.Mutex
	texts        []string
	typed        []string
	keys         []desktop.KeyEvent
	offers       [][]string
	sources      [][]desktop.FileSource
	images       [][]byte
	remoteImages [][]byte
	offer        desktop.FileOffer
	received     []desktop.ReceivedFiles
	err          error
	hold         bool
	release      chan struct{}
	started      chan struct{}
}

func newFileDesktop() *fileDesktop {
	return &fileDesktop{followingDesktop: newFollowingDesktop(64, 48, false), started: make(chan struct{}, 16)}
}

func (s *fileDesktop) SetClipboardFiles(paths []string) (desktop.FileOffer, error) {
	s.mu.Lock()
	s.offers = append(s.offers, append([]string(nil), paths...))
	hold, release := s.hold, s.release
	offer, err := s.offer, s.err
	s.mu.Unlock()
	s.started <- struct{}{}
	if hold {
		<-release
	}
	return offer, err
}

func (s *fileDesktop) SetClipboardFileSources(files []desktop.FileSource) (desktop.FileOffer, error) {
	s.mu.Lock()
	s.sources = append(s.sources, append([]desktop.FileSource(nil), files...))
	offer, err := s.offer, s.err
	s.mu.Unlock()
	s.started <- struct{}{}
	return offer, err
}

func (s *fileDesktop) SetClipboard(text string) error {
	s.mu.Lock()
	s.texts = append(s.texts, text)
	s.mu.Unlock()
	return nil
}

func (s *fileDesktop) SetClipboardImage(png []byte) error {
	s.mu.Lock()
	s.images = append(s.images, append([]byte(nil), png...))
	s.mu.Unlock()
	return nil
}

func (s *fileDesktop) RemoteClipboardImage() ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.remoteImages) == 0 {
		return nil, false
	}
	png := s.remoteImages[0]
	s.remoteImages = s.remoteImages[1:]
	return png, true
}

// deliverImage queues a picture the server copied for the next pump to read.
func (s *fileDesktop) deliverImage(png []byte) {
	s.mu.Lock()
	s.remoteImages = append(s.remoteImages, append([]byte(nil), png...))
	s.mu.Unlock()
}

func (s *fileDesktop) RemoteFiles() (desktop.ReceivedFiles, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.received) == 0 {
		return desktop.ReceivedFiles{}, false
	}
	files := s.received[0]
	s.received = s.received[1:]
	return files, true
}

func (s *fileDesktop) ReceivingFiles() (desktop.FileProgress, bool) {
	return desktop.FileProgress{}, false
}

func (s *fileDesktop) CancelReceivingFiles() {}

func (s *fileDesktop) SendText(text string) error {
	s.mu.Lock()
	s.typed = append(s.typed, text)
	s.mu.Unlock()
	return nil
}

func (s *fileDesktop) SendKey(event desktop.KeyEvent) error {
	s.mu.Lock()
	s.keys = append(s.keys, event)
	s.mu.Unlock()
	return nil
}

// pasted reports whether Ctrl+V was pressed and let go of, in that order.
func (s *fileDesktop) pasted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := []desktop.KeyEvent{{Key: desktop.KeyControl, Down: true}, {Rune: 'v', Down: true}, {Rune: 'v'}, {Key: desktop.KeyControl}}
	return len(s.keys) >= len(want) && slices.Equal(s.keys[len(s.keys)-len(want):], want)
}

func (s *fileDesktop) typedTexts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.typed...)
}

func (s *fileDesktop) sentTexts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.texts...)
}

func (s *fileDesktop) offered() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.offers...)
}

// offeredSources returns the source offers made so far.
func (s *fileDesktop) offeredSources() [][]desktop.FileSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]desktop.FileSource(nil), s.sources...)
}

func (s *fileDesktop) offeredImages() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.images...)
}

// fileDesktopState is a window with one desktop host open on remote, in front.
// Only the clipboard options of what it is given are used.
func fileDesktopState(t *testing.T, remote desktop.Session, clipboard bool, options Options) (*State, *Session) {
	t.Helper()
	_, base := newWorld(t)
	state := newTestState(t, base)
	state.options.Invalidate = func() {}
	if options.ClipboardFiles != nil {
		state.options.ClipboardFiles = options.ClipboardFiles
	}
	if options.ClipboardFilesImage != nil {
		state.options.ClipboardFilesImage = options.ClipboardFilesImage
	}
	if options.ClipboardText != nil {
		state.options.ClipboardText = options.ClipboardText
	}
	if options.ClipboardImagePNG != nil {
		state.options.ClipboardImagePNG = options.ClipboardImagePNG
	}
	if options.SetClipboardImage != nil {
		state.options.SetClipboardImage = options.SetClipboardImage
		if options.SetClipboardImageWithSequence == nil {
			state.options.SetClipboardImageWithSequence = nil
		}
	}
	if options.SetClipboardImageWithSequence != nil {
		state.options.SetClipboardImageWithSequence = options.SetClipboardImageWithSequence
	}
	if options.SetClipboardFiles != nil {
		state.options.SetClipboardFiles = options.SetClipboardFiles
	}
	if options.SetClipboardText != nil {
		state.options.SetClipboardText = options.SetClipboardText
		if options.SetClipboardTextWithSequence == nil {
			state.options.SetClipboardTextWithSequence = nil
		}
	}
	if options.SetClipboardTextWithSequence != nil {
		state.options.SetClipboardTextWithSequence = options.SetClipboardTextWithSequence
	}
	if options.SetClipboardFilePromises != nil {
		state.options.SetClipboardFilePromises = options.SetClipboardFilePromises
	}
	if options.ClipboardFilePromises != nil {
		state.options.ClipboardFilePromises = options.ClipboardFilePromises
	}
	state.connectionReconnect = reconnectOff
	state.dialDesktop = func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		return remote, nil
	}
	addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP, Clipboard: clipboard})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the picture", func() bool {
		return session.desk != nil && session.phase == sshconn.PhaseConnected
	})
	state.activeSection = sectionTerminal
	return state, session
}

func waitForOffer(t *testing.T, remote *fileDesktop) {
	t.Helper()
	select {
	case <-remote.started:
	case <-time.After(5 * time.Second):
		t.Fatal("no files were offered")
	}
}

func noOffer(t *testing.T, remote *fileDesktop) {
	t.Helper()
	select {
	case <-remote.started:
		t.Fatalf("files were offered: %v", remote.offered())
	case <-time.After(60 * time.Millisecond):
	}
}

func copiedFiles(t *testing.T, names ...string) []string {
	t.Helper()
	dir := t.TempDir()
	paths := make([]string, len(names))
	for index, name := range names {
		paths[index] = filepath.Join(dir, name)
		if err := os.WriteFile(paths[index], []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

func dropPoint(t *testing.T, state *State, session *Session) (x, y float32) {
	t.Helper()
	var canvas gfx.Canvas
	state.Resize(gfx.Size{Width: 1200, Height: 800})
	state.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	_, bounds, ok := state.paneAt(600, 400)
	if !ok {
		t.Fatal("no pane under the middle of the window")
	}
	return bounds.X + bounds.Width/2, bounds.Y + bounds.Height/2
}

func pasteEvent(kind app.TextEventKind, text string) app.TextEvent {
	return app.TextEvent{Kind: kind, Text: text}
}

// promisingDesktop is a desktop whose protocol leaves the remote clipboard's
// files on the server until a paste reads them: it hands out a list, reads
// ranges as they are asked for, and records what happened to the list.
type promisingDesktop struct {
	*fileDesktop
	mu        sync.Mutex
	list      desktop.ClipboardFileList
	hasList   bool
	data      map[int][]byte
	reads     []promiseRead
	released  []uint64
	downloads []uint64
	text      string
	hasText   bool
}

func (s *promisingDesktop) RemoteClipboard() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text, ok := s.text, s.hasText
	s.hasText = false
	return text, ok
}

type promiseRead struct {
	version uint64
	index   int
	offset  int64
	length  int
}

func newPromisingDesktop() *promisingDesktop {
	return &promisingDesktop{fileDesktop: newFileDesktop()}
}

func (s *promisingDesktop) RemoteFileList() (desktop.ClipboardFileList, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasList {
		return desktop.ClipboardFileList{}, false
	}
	list := s.list
	s.hasList = false
	return list, true
}

func (s *promisingDesktop) ReadRemoteFile(version uint64, index int, offset int64, length int) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, promiseRead{version: version, index: index, offset: offset, length: length})
	body := s.data[index]
	if offset >= int64(len(body)) {
		return nil, nil
	}
	end := offset + int64(length)
	if end > int64(len(body)) {
		end = int64(len(body))
	}
	return append([]byte(nil), body[offset:end]...), nil
}

func (s *promisingDesktop) ReleaseRemoteFileList(version uint64) {
	s.mu.Lock()
	s.released = append(s.released, version)
	s.mu.Unlock()
}

func (s *promisingDesktop) DownloadRemoteFileList(version uint64) error {
	s.mu.Lock()
	s.downloads = append(s.downloads, version)
	s.mu.Unlock()
	return nil
}

func (s *promisingDesktop) promisedReads() []promiseRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]promiseRead(nil), s.reads...)
}

func (s *promisingDesktop) releasedVersions() []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint64(nil), s.released...)
}

func (s *promisingDesktop) downloadedVersions() []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint64(nil), s.downloads...)
}

// receiveOnlyState is a desktop session on a computer whose clipboard cannot
// hold promised files, so a remote copy is saved or waits to be received.
func receiveOnlyState(t *testing.T, remote *promisingDesktop) (*State, *Session) {
	t.Helper()
	return fileDesktopState(t, remote, true, Options{
		SetClipboardText:      func(string) error { return nil },
		ClipboardFilePromises: func() bool { return false },
		SetClipboardFilePromises: func([]app.FilePromise, func()) error {
			t.Error("a promise was made on a clipboard that cannot hold one")
			return nil
		},
	})
}

func clickDesktopClipboardSwitch(t *testing.T, state *State, session *Session) {
	t.Helper()
	size := gfx.Size{Width: 1400, Height: 900}
	canvas := &gfx.Canvas{}
	canvas.SetPixelScale(1)
	state.Resize(size)
	canvas.BeginFrame()
	state.Paint(canvas, size)
	canvas.EndFrame()
	hit, ok := hitByID(canvas, state.paneIdentity(session, hitDesktopClipboard))
	if !ok {
		t.Fatal("the status line's clipboard switch was not painted")
	}
	state.Click(hit.ID)
}
