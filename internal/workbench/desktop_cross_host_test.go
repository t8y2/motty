package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"motty/internal/desktop"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func applyClipboardTestOptions(state *State, options Options) {
	state.options.Invalidate = func() {}
	state.options.ClipboardText = options.ClipboardText
	state.options.ClipboardFiles = options.ClipboardFiles
	state.options.SetClipboardText = options.SetClipboardText
	state.options.SetClipboardFiles = options.SetClipboardFiles
	state.options.ClipboardFilePromises = options.ClipboardFilePromises
	state.options.SetClipboardFilePromises = options.SetClipboardFilePromises
	state.options.ClipboardSequence = options.ClipboardSequence
	if options.Group != nil {
		state.options.Group = options.Group
		options.Group.join(state)
	}
}

// crossHostState is one window with two RDP hosts, A then B, each backed by
// its own fake session. Both sessions share the options' clipboard through the
// helpers below, as the system clipboard does.
func crossHostState(t *testing.T, remoteA, remoteB desktop.Session, options Options) (*State, *Session, *Session) {
	t.Helper()
	_, base := newWorld(t)
	state := newTestState(t, base)
	applyClipboardTestOptions(state, options)
	state.connectionReconnect = reconnectOff
	state.dialDesktop = func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		if request.Host.Label == "A" {
			return remoteA, nil
		}
		return remoteB, nil
	}
	hostA := addStreamHost(state, Host{Label: "A", Address: "a.example.com", User: "alice", Protocol: protocolRDP, Clipboard: true})
	hostB := addStreamHost(state, Host{Label: "B", Address: "b.example.com", User: "alice", Protocol: protocolRDP, Clipboard: true})
	state.openHostSession(hostA)
	var sessionA *Session
	waitUntil(t, state, "session A", func() bool {
		for i := range state.sessions {
			if state.sessions[i].host.ID == hostA.ID && state.sessions[i].phase == sshconn.PhaseConnected && state.sessions[i].desk != nil {
				sessionA = &state.sessions[i]
				return true
			}
		}
		return false
	})
	state.openHostSession(hostB)
	var sessionB *Session
	waitUntil(t, state, "session B", func() bool {
		for i := range state.sessions {
			if state.sessions[i].host.ID == hostB.ID && state.sessions[i].phase == sshconn.PhaseConnected && state.sessions[i].desk != nil {
				sessionB = &state.sessions[i]
				return true
			}
		}
		return false
	})
	state.activeSection = sectionTerminal
	state.WindowConfig(app.Config{}).OnActivate()
	return state, sessionA, sessionB
}

// singleHostWindow is another window of the same process with one RDP host.
func singleHostWindow(t *testing.T, label string, remote desktop.Session, options Options) (*State, *Session) {
	t.Helper()
	_, base := newWorld(t)
	state := newTestState(t, base)
	applyClipboardTestOptions(state, options)
	state.connectionReconnect = reconnectOff
	state.dialDesktop = func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		return remote, nil
	}
	host := addStreamHost(state, Host{Label: label, Address: strings.ToLower(label) + ".example.com", User: "alice", Protocol: protocolRDP, Clipboard: true})
	state.openHostSession(host)
	var session *Session
	waitUntil(t, state, "session "+label, func() bool {
		for i := range state.sessions {
			if state.sessions[i].host.ID == host.ID && state.sessions[i].phase == sshconn.PhaseConnected && state.sessions[i].desk != nil {
				session = &state.sessions[i]
				return true
			}
		}
		return false
	})
	state.activeSection = sectionTerminal
	return state, session
}

func activateDesktopTab(t *testing.T, state *State, session *Session) {
	t.Helper()
	ws, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		t.Fatal("session has no workspace")
	}
	if !state.activateWorkspace(ws) {
		t.Fatal("activate workspace failed")
	}
	state.activeSection = sectionTerminal
	state.Wake()
}

// deliverFiles queues a remote clipboard's file list and its bytes for the
// next pumps, bumping the session's announcement version.
func deliverFiles(remote *fileCopyDesktop, files []desktop.FileListing, data map[int][]byte) {
	remote.data = data
	remote.list = desktop.ClipboardFileList{Version: 41, Files: files}
	remote.hasList = true
	remote.version++
}

// clipboardFilesFixture is the local clipboard of a test: file paths and text
// that the options read and write, changed together as a copy by a file
// manager is.
type clipboardFilesFixture struct {
	mu    sync.Mutex
	text  string
	paths []string
	seq   uint32
}

func (c *clipboardFilesFixture) options(promises bool) Options {
	return Options{
		ClipboardFilePromises: func() bool { return promises },
		ClipboardText: func() (string, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.text, nil
		},
		ClipboardFiles: func() ([]string, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			return slices.Clone(c.paths), nil
		},
		SetClipboardText: func(text string) error {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.text, c.paths = text, nil
			c.seq++
			return nil
		},
		SetClipboardFiles: func(paths []string) error {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.paths = slices.Clone(paths)
			c.text = ""
			for _, path := range paths {
				if c.text != "" {
					c.text += "\n"
				}
				c.text += filepath.Base(path)
			}
			c.seq++
			return nil
		},
		ClipboardSequence: func() uint32 {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.seq + 1
		},
	}
}

func (c *clipboardFilesFixture) files() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.paths)
}

// Copying files in one RDP host and pasting in the other offers the received
// files to the second host.
func TestCrossHostCopiedFilesPasteIntoAnotherHost(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	paths := copiedFiles(t, "file")
	clipboard := &clipboardFilesFixture{}
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, clipboard.options(false))
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	if got := remoteA.downloadedVersions(); !slices.Equal(got, []uint64{41}) {
		t.Fatalf("A downloads %v", got)
	}
	remoteA.mu.Lock()
	remoteA.received = []desktop.ReceivedFiles{{Paths: paths, Files: 1}}
	remoteA.mu.Unlock()
	state.Wake()
	if got := clipboard.files(); !slices.Equal(got, paths) {
		t.Fatalf("local clipboard files %v, want %v", got, paths)
	}
	activateDesktopTab(t, state, sessionB)
	state.pasteDesktopFromClipboard(sessionB.desk)
	waitUntil(t, state, "B offered the copied files", func() bool { return len(remoteB.offered()) > 0 })
	if got := remoteB.offered()[0]; !slices.Equal(got, paths) {
		t.Fatalf("B offered %v, want %v", got, paths)
	}
	waitUntil(t, state, "the paste chord in B", remoteB.pasted)
}

// Switching to the other host while the first host's copy is still arriving
// keeps that copy, so the paste there still receives the files.
func TestCrossHostCopyFinishesAfterSwitchingTabs(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	paths := copiedFiles(t, "file")
	clipboard := &clipboardFilesFixture{}
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, clipboard.options(false))
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	activateDesktopTab(t, state, sessionB)
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	if got := remoteA.downloadedVersions(); !slices.Equal(got, []uint64{41}) {
		t.Fatalf("A downloads %v", got)
	}
	remoteA.mu.Lock()
	remoteA.received = []desktop.ReceivedFiles{{Paths: paths, Files: 1}}
	remoteA.mu.Unlock()
	state.Wake()
	if got := clipboard.files(); !slices.Equal(got, paths) {
		t.Fatalf("local clipboard files %v, want %v", got, paths)
	}
	state.pasteDesktopFromClipboard(sessionB.desk)
	waitUntil(t, state, "B offered the copied files", func() bool { return len(remoteB.offered()) > 0 })
	if got := remoteB.offered()[0]; !slices.Equal(got, paths) {
		t.Fatalf("B offered %v, want %v", got, paths)
	}
}

// On Windows the files copied on a remote desktop are promised to the local
// clipboard until pasted. Pasting them into another remote desktop saves the
// promised files once and offers them there.
func TestCrossHostPromisedFilesPasteIntoAnotherHost(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	var mu sync.Mutex
	var promises []app.FilePromise
	var release func()
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error {
		mu.Lock()
		defer mu.Unlock()
		promises, release = files, released
		return nil
	}
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	mu.Lock()
	if len(promises) != 1 || promises[0].Name != "file" || release == nil {
		mu.Unlock()
		t.Fatalf("promises on the clipboard: %+v", promises)
	}
	mu.Unlock()
	if got := clipboard.files(); len(got) != 0 {
		t.Fatalf("promised files were written to the local clipboard as %v", got)
	}
	activateDesktopTab(t, state, sessionB)
	state.pasteDesktopFromClipboard(sessionB.desk)
	waitUntil(t, state, "B offered the promised files", func() bool { return len(remoteB.offered()) > 0 })
	waitUntil(t, state, "the paste chord in B", remoteB.pasted)
	offered := remoteB.offered()
	if len(offered) != 1 || len(offered[0]) != 1 {
		t.Fatalf("B offered %v", offered)
	}
	staged := offered[0][0]
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(staged)) })
	if body, err := os.ReadFile(staged); err != nil || string(body) != "hello" {
		t.Fatalf("staged file %q: %v", body, err)
	}
	reads := remoteA.promisedReads()
	if len(reads) == 0 {
		t.Fatal("promised files were not read from the source host")
	}
	// Another paste of the same promise reuses the staged files.
	state.pasteDesktopFromClipboard(sessionB.desk)
	state.Wake()
	if len(remoteB.offered()) != 1 || len(remoteA.promisedReads()) != len(reads) {
		t.Fatalf("second paste re-offered %v or re-read %d reads, want %d", remoteB.offered(), len(remoteA.promisedReads()), len(reads))
	}
}

// A promise whose copy arrived while the user already moved to the other host
// still reaches that host.
func TestCrossHostPromiseWaitsAcrossTabSwitch(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error { return nil }
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	activateDesktopTab(t, state, sessionB)
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	state.pasteDesktopFromClipboard(sessionB.desk)
	waitUntil(t, state, "B offered the promised files", func() bool { return len(remoteB.offered()) > 0 })
	offered := remoteB.offered()
	if len(offered) != 1 || len(offered[0]) != 1 {
		t.Fatalf("B offered %v", offered)
	}
	staged := offered[0][0]
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(staged)) })
	if body, err := os.ReadFile(staged); err != nil || string(body) != "hello" {
		t.Fatalf("staged file %q: %v", body, err)
	}
}

// A promise replaced on the local clipboard is not pasted into another host.
func TestCrossHostReleasedPromiseIsNotPasted(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	var mu sync.Mutex
	var release func()
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error {
		mu.Lock()
		defer mu.Unlock()
		release = released
		return nil
	}
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	mu.Lock()
	released := release
	mu.Unlock()
	if released == nil {
		t.Fatal("no promise was put on the clipboard")
	}
	released()
	state.Wake()
	if got := remoteA.releasedVersions(); !slices.Contains(got, uint64(41)) {
		t.Fatalf("source list released %v, want 41", got)
	}
	activateDesktopTab(t, state, sessionB)
	state.pasteDesktopFromClipboard(sessionB.desk)
	state.Wake()
	noOffer(t, remoteB.fileDesktop)
}

// Promised files also cross between two windows of this process, and a copy
// still arriving when the other window takes the foreground is not revoked.
func TestCrossHostPromisedFilesPasteAcrossWindows(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	group := NewGroup()
	options := clipboard.options(true)
	options.Group = group
	var mu sync.Mutex
	var promises []app.FilePromise
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error {
		mu.Lock()
		promises = files
		mu.Unlock()
		return nil
	}
	stateA, sessionA := singleHostWindow(t, "A", remoteA, options)
	stateB, sessionB := singleHostWindow(t, "B", remoteB, options)
	windowA := stateA.WindowConfig(app.Config{})
	windowA.OnActivate()
	stateA.Wake()
	stateA.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	windowA.OnDeactivate()
	windowB := stateB.WindowConfig(app.Config{})
	windowB.OnActivate()
	stateB.Wake()
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	stateA.Wake()
	mu.Lock()
	installed := len(promises)
	mu.Unlock()
	if installed != 1 {
		t.Fatalf("promises installed %d, want 1", installed)
	}
	stateB.pasteDesktopFromClipboard(sessionB.desk)
	waitUntil(t, stateB, "B offered the promised files", func() bool { return len(remoteB.offered()) > 0 })
	waitUntil(t, stateB, "the paste chord in B", remoteB.pasted)
	offered := remoteB.offered()
	if len(offered) != 1 || len(offered[0]) != 1 {
		t.Fatalf("B offered %v", offered)
	}
	staged := offered[0][0]
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(staged)) })
	if body, err := os.ReadFile(staged); err != nil || string(body) != "hello" {
		t.Fatalf("staged file %q: %v", body, err)
	}
}

// A local copy replaces the promise even when the platform's release callback
// has not run yet; pasting into another host offers the new text, not the old
// promised files.
func TestCrossHostStalePromiseNotPastedAfterLocalCopy(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error { return nil }
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	if err := options.SetClipboardText("local copy"); err != nil {
		t.Fatal(err)
	}
	activateDesktopTab(t, state, sessionB)
	state.pasteDesktopFromClipboard(sessionB.desk)
	state.Wake()
	noOffer(t, remoteB.fileDesktop)
	if got := remoteB.sentTexts(); !slices.Contains(got, "local copy") {
		t.Fatalf("B was offered text %q, want the local copy", got)
	}
}

type blockingReadDesktop struct {
	*fileCopyDesktop
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (remote *blockingReadDesktop) ReadRemoteFile(version uint64, index int, offset int64, length int) ([]byte, error) {
	remote.once.Do(func() { close(remote.started) })
	<-remote.release
	return remote.fileCopyDesktop.ReadRemoteFile(version, index, offset, length)
}

// The clipboard notification caused by the promise itself must not cancel a
// paste into another host that is already saving those files.
func TestCrossHostPromisePasteSurvivesOwnClipboardNotification(t *testing.T) {
	remoteA := &blockingReadDesktop{
		fileCopyDesktop: &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5},
		started:         make(chan struct{}),
		release:         make(chan struct{}),
	}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error { return nil }
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	deliverFiles(remoteA.fileCopyDesktop, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	activateDesktopTab(t, state, sessionB)
	state.pasteDesktopFromClipboard(sessionB.desk)
	select {
	case <-remoteA.started:
	case <-time.After(5 * time.Second):
		t.Fatal("saving the promised files did not start")
	}
	state.ClipboardChanged()
	state.Wake()
	close(remoteA.release)
	waitUntil(t, state, "B offered the promised files", func() bool { return len(remoteB.offered()) > 0 })
	waitUntil(t, state, "the paste chord in B", remoteB.pasted)
	offered := remoteB.offered()
	if len(offered) != 1 || len(offered[0]) != 1 {
		t.Fatalf("B offered %v", offered)
	}
	staged := offered[0][0]
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(staged)) })
	if body, err := os.ReadFile(staged); err != nil || string(body) != "hello" {
		t.Fatalf("staged file %q: %v", body, err)
	}
}

type failingReadDesktop struct {
	*fileCopyDesktop
	fail int
}

func (remote *failingReadDesktop) ReadRemoteFile(version uint64, index int, offset int64, length int) ([]byte, error) {
	if index == remote.fail {
		return nil, errors.New("the source file could not be read")
	}
	return remote.fileCopyDesktop.ReadRemoteFile(version, index, offset, length)
}

// A promised file that cannot be read is counted and left out while the other
// promised files still reach the other host.
func TestCrossHostPromiseSkipsUnreadableFile(t *testing.T) {
	remoteA := &failingReadDesktop{fileCopyDesktop: &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}, fail: 0}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error { return nil }
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	deliverFiles(remoteA.fileCopyDesktop, []desktop.FileListing{
		{Name: "bad", Size: 5},
		{Name: "good", Size: 5},
	}, map[int][]byte{0: []byte("hello"), 1: []byte("hello")})
	state.Wake()
	activateDesktopTab(t, state, sessionB)
	state.pasteDesktopFromClipboard(sessionB.desk)
	waitUntil(t, state, "B offered the readable file", func() bool { return len(remoteB.offered()) > 0 })
	offered := remoteB.offered()
	if len(offered) != 1 || len(offered[0]) != 1 || filepath.Base(offered[0][0]) != "good" {
		t.Fatalf("B offered %v, want only good", offered)
	}
	staged := offered[0][0]
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(staged)) })
	if body, err := os.ReadFile(staged); err != nil || string(body) != "hello" {
		t.Fatalf("staged file %q: %v", body, err)
	}
}
