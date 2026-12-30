package workbench

import (
	"context"
	"errors"
	"io"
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
// clipboard until pasted. Another remote desktop sees those files on its
// clipboard as soon as the user comes to it, so its own paste is available,
// and reads their bytes from the source desktop only when it pastes them.
func TestCrossHostPromisedFilesOfferedWhenSwitchingHosts(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	var state *State
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error {
		if state != nil {
			state.ClipboardChanged()
		}
		return nil
	}
	var sessionA, sessionB *Session
	state, sessionA, sessionB = crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	if got := clipboard.files(); len(got) != 0 {
		t.Fatalf("promised files were written to the local clipboard as %v", got)
	}
	if got := remoteB.offeredSources(); len(got) != 0 {
		t.Fatalf("the background host was offered %v", got)
	}
	activateDesktopTab(t, state, sessionB)
	waitUntil(t, state, "B offered the promised files", func() bool { return len(remoteB.offeredSources()) > 0 })
	offers := remoteB.offeredSources()
	if len(offers) != 1 || len(offers[0]) != 1 {
		t.Fatalf("B was offered %v, want the one promised file", offers)
	}
	source := offers[0][0]
	if source.Name != "file" || source.Dir || source.Size != 5 || source.Open == nil {
		t.Fatalf("B was offered %+v, want file of 5 bytes with its content", source)
	}
	if reads := remoteA.promisedReads(); len(reads) != 0 {
		t.Fatalf("offering the promised files read %v from the source host", reads)
	}
	if body := readSourceFile(t, source); body != "hello" {
		t.Fatalf("the offered file read %q, want hello", body)
	}
	if reads := remoteA.promisedReads(); len(reads) == 0 {
		t.Fatal("reading the offered file did not read the source host")
	}
}

// readSourceFile opens one offered source and reads it whole.
func readSourceFile(t *testing.T, source desktop.FileSource) string {
	t.Helper()
	if source.Open == nil {
		t.Fatalf("source %q has no content", source.Name)
	}
	reader, err := source.Open()
	if err != nil {
		t.Fatalf("opening source %q: %v", source.Name, err)
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading source %q: %v", source.Name, err)
	}
	return string(body)
}

// findSource returns the offered entry named name.
func findSource(t *testing.T, sources []desktop.FileSource, name string) desktop.FileSource {
	t.Helper()
	for _, source := range sources {
		if source.Name == name {
			return source
		}
	}
	t.Fatalf("no source named %q in %+v", name, sources)
	return desktop.FileSource{}
}

// Pressing paste in the other host offers the same promised files and sends
// the paste chord; the source is read once when the offer is consumed.
func TestCrossHostPromisedFilesPasteIntoAnotherHost(t *testing.T) {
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
	activateDesktopTab(t, state, sessionB)
	state.pasteDesktopFromClipboard(sessionB.desk)
	waitUntil(t, state, "B offered the promised files", func() bool { return len(remoteB.offeredSources()) > 0 })
	waitUntil(t, state, "the paste chord in B", remoteB.pasted)
	offers := remoteB.offeredSources()
	if len(offers) != 1 || len(offers[0]) != 1 {
		t.Fatalf("B was offered %v, want the one promised file", offers)
	}
	if body := readSourceFile(t, offers[0][0]); body != "hello" {
		t.Fatalf("the offered file read %q, want hello", body)
	}
	reads := remoteA.promisedReads()
	if len(reads) == 0 {
		t.Fatal("the promised files were not read from the source host")
	}
	// Another paste of the same promise re-offers nothing and reads nothing.
	state.pasteDesktopFromClipboard(sessionB.desk)
	state.Wake()
	if len(remoteB.offeredSources()) != 1 || len(remoteA.promisedReads()) != len(reads) {
		t.Fatalf("second paste re-offered %v or re-read %d reads, want %d", remoteB.offeredSources(), len(remoteA.promisedReads()), len(reads))
	}
}

// A promise whose copy arrived while the user already moved to the other host
// still reaches that host.
func TestCrossHostPromiseWaitsAcrossTabSwitch(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	var state *State
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error {
		if state != nil {
			state.ClipboardChanged()
		}
		return nil
	}
	var sessionA, sessionB *Session
	state, sessionA, sessionB = crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	activateDesktopTab(t, state, sessionB)
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	waitUntil(t, state, "B offered the promised files", func() bool { return len(remoteB.offeredSources()) > 0 })
	state.pasteDesktopFromClipboard(sessionB.desk)
	waitUntil(t, state, "the paste chord in B", remoteB.pasted)
	offers := remoteB.offeredSources()
	if len(offers) != 1 || len(offers[0]) != 1 {
		t.Fatalf("B was offered %v, want the one promised file", offers)
	}
	if body := readSourceFile(t, offers[0][0]); body != "hello" {
		t.Fatalf("the offered file read %q, want hello", body)
	}
}

// The source has announced files, but the descriptors are still on the wire
// when the user switches to B and presses Paste. B must not paste the old
// clipboard while waiting for the new selection.
func TestCrossHostPasteBeforeFileList(t *testing.T) {
	for _, mode := range []string{
		"tabs", "windows", "queued list", "repeat announcement", "download", "new local copy",
		"repeat during paste", "older pending copy", "target resync", "target acknowledgement",
		"new target copy", "new target copy during offer", "leave target", "sharing off", "timeout", "cancel confirmation", "local before switch",
	} {
		t.Run(mode, func(t *testing.T) {
			a := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
			b := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
			if mode == "new target copy during offer" {
				b.version = 0 // B has not announced a clipboard yet.
			}
			clip := &clipboardFilesFixture{text: "old"}
			download := mode == "download" || mode == "local before switch"
			options := clip.options(!download)
			var from, to *State
			var source, target *Session
			options.SetClipboardFilePromises = func([]app.FilePromise, func()) error {
				if err := options.SetClipboardText(""); err != nil {
					return err
				}
				if options.Group != nil {
					options.Group.ClipboardChanged()
				} else {
					from.ClipboardChanged()
				}
				return nil
			}
			if mode == "windows" || mode == "older pending copy" {
				options.Group = NewGroup()
				if mode == "older pending copy" {
					// C is first in window order but A is the newer copy.
					c := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
					older, previous := singleHostWindow(t, "C", c, options)
					older.WindowConfig(app.Config{}).OnActivate()
					older.Wake()
					older.rdpConfirmFiles = true
					older.desktopKey(previous, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
					c.version++
					c.deliverList(5)
					older.Wake()
					older.WindowConfig(app.Config{}).OnDeactivate()
					if !previous.desk.files.hasPending || !previous.desk.files.receive.away {
						t.Fatal("older copy not pending")
					}
				}
				from, source = singleHostWindow(t, "A", a, options)
				to, target = singleHostWindow(t, "B", b, options)
				to.WindowConfig(app.Config{}).OnDeactivate()
				from.WindowConfig(app.Config{}).OnActivate()
				from.Wake()
			} else {
				from, source, target = crossHostState(t, a, b, options)
				to = from
				activateDesktopTab(t, from, source)
			}
			from.desktopKey(source, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
			a.version++
			a.listPending = true
			if download || mode == "cancel confirmation" {
				from.rdpConfirmFiles = mode == "cancel confirmation"
				a.listPending = false
				a.deliverList(5)
				from.Wake()
			}
			if mode == "local before switch" {
				// The native clipboard has changed, but the watcher is late.
				if err := options.SetClipboardText("fresh"); err != nil {
					t.Fatal(err)
				}
			}
			if from == to {
				activateDesktopTab(t, to, target)
				a.repeat = mode == "repeat during paste"
				if mode == "queued list" {
					// The protocol has answered but the workbench has not run Wake yet.
					a.listPending = false
					a.deliverList(5)
					a.data = map[int][]byte{0: []byte("hello")}
				}
				to.desktopKey(target, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
			} else {
				from.WindowConfig(app.Config{}).OnDeactivate()
				to.WindowConfig(app.Config{}).OnActivate()
				to.Wake()
				to.executeShortcut(shortcutPaste)
			}
			if mode == "local before switch" {
				if !b.pasted() || !slices.Contains(b.sentTexts(), "fresh") {
					t.Fatal("stale download blocked the new local paste")
				}
				return
			}
			if b.pasted() {
				t.Fatal("pasted the previous clipboard while the source copy was still pending")
			}
			switch mode {
			case "repeat announcement":
				a.first = a.version
				a.version++
			case "new target copy":
				b.version++
			case "target resync":
				b.localOffers++
				to.Wake()
			case "new local copy":
				if err := options.SetClipboardText("new"); err != nil {
					t.Fatal(err)
				}
			case "leave target":
				to.WindowConfig(app.Config{}).OnDeactivate()
			case "sharing off":
				from.setDesktopClipboard(source.desk, false)
			case "timeout":
				target.desk.pasteDeadline = time.Now().Add(-time.Second)
			}
			switch mode {
			case "queued list":
				// Already delivered.
			case "download":
				a.received = []desktop.ReceivedFiles{{Paths: copiedFiles(t, "file"), Files: 1}}
			case "cancel confirmation":
				from.clickDesktopFileCancel(hitDesktopFileCancelFor.At(int(source.ID)))
				if len(a.downloadedVersions()) != 0 || !slices.Equal(a.releasedVersions(), []uint64{41}) {
					t.Fatal("cancelled list not released")
				}
			default:
				a.listPending = false
				a.deliverList(5)
				a.data = map[int][]byte{0: []byte("hello")}
			}
			from.Wake()
			switch mode {
			case "new target copy during offer":
				// A has published the native clipboard and Motty has started B's
				// file offer. B copies before the next Wake consumes the result.
				b.version++
			case "target acknowledgement":
				// Offering A's files changes the local offer version, but B
				// has not announced a new remote clipboard.
				b.localOffers++
				b.offerPending = true
			}
			to.Wake()
			waitUntil(t, to, "offer completed", func() bool { return !target.desk.files.busy() })
			if mode == "target acknowledgement" {
				if b.pasted() {
					t.Fatal("pasted before B acknowledged the file offer")
				}
				b.offerPending, b.offerAccepted = false, true
				to.Wake()
			}
			if mode == "download" {
				if !b.pasted() || len(b.offered()) != 1 || !slices.Equal(b.offered()[0], clip.files()) {
					t.Fatalf("paste=%t offers=%v", b.pasted(), b.offered())
				}
				return
			}
			switch mode {
			case "new target copy", "new target copy during offer", "new local copy", "leave target", "sharing off", "timeout", "cancel confirmation":
				if b.pasted() {
					t.Fatal("pasted after cancellation")
				}
				return
			}
			if !b.pasted() || len(a.promisedReads()) != 0 {
				t.Fatalf("paste=%t, premature reads=%v", b.pasted(), a.promisedReads())
			}
			offers := b.offeredSources()
			if len(offers) != 1 || len(offers[0]) != 1 || offers[0][0].Name != "file" ||
				offers[0][0].Size != 5 || readSourceFile(t, offers[0][0]) != "hello" {
				t.Fatalf("unexpected offer %v", offers)
			}
		})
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
	if got := remoteB.offeredSources(); len(got) != 0 {
		t.Fatalf("B was offered released files %v", got)
	}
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
	waitUntil(t, stateB, "B offered the promised files", func() bool { return len(remoteB.offeredSources()) > 0 })
	waitUntil(t, stateB, "the paste chord in B", remoteB.pasted)
	offers := remoteB.offeredSources()
	if len(offers) != 1 || len(offers[0]) != 1 {
		t.Fatalf("B was offered %v, want the one promised file", offers)
	}
	if body := readSourceFile(t, offers[0][0]); body != "hello" {
		t.Fatalf("the offered file read %q, want hello", body)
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
	if got := remoteB.offeredSources(); len(got) != 0 {
		t.Fatalf("B was offered stale promised files %v", got)
	}
	if got := remoteB.sentTexts(); !slices.Contains(got, "local copy") {
		t.Fatalf("B was offered text %q, want the local copy", got)
	}
}

// blockingSourcesDesktop holds the source offer sent to the target host until
// released, as a connection still starting its clipboard channel would.
type blockingSourcesDesktop struct {
	*fileCopyDesktop
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (remote *blockingSourcesDesktop) SetClipboardFileSources(files []desktop.FileSource) (desktop.FileOffer, error) {
	remote.once.Do(func() { close(remote.started) })
	<-remote.release
	return remote.fileCopyDesktop.SetClipboardFileSources(files)
}

// The clipboard notification caused by the promise itself must not cancel an
// offer of those files to another host or the paste waiting for it.
func TestCrossHostPromisePasteSurvivesOwnClipboardNotification(t *testing.T) {
	remoteA := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
	remoteB := &blockingSourcesDesktop{
		fileCopyDesktop: &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5},
		started:         make(chan struct{}),
		release:         make(chan struct{}),
	}
	clipboard := &clipboardFilesFixture{}
	options := clipboard.options(true)
	options.SetClipboardFilePromises = func(files []app.FilePromise, released func()) error { return nil }
	state, sessionA, sessionB := crossHostState(t, remoteA, remoteB, options)
	activateDesktopTab(t, state, sessionA)
	state.desktopKey(sessionA, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
	deliverFiles(remoteA, []desktop.FileListing{{Name: "file", Size: 5}}, map[int][]byte{0: []byte("hello")})
	state.Wake()
	activateDesktopTab(t, state, sessionB)
	select {
	case <-remoteB.started:
	case <-time.After(5 * time.Second):
		t.Fatal("offering the promised files to B did not start")
	}
	state.pasteDesktopFromClipboard(sessionB.desk)
	state.ClipboardChanged()
	state.Wake()
	close(remoteB.release)
	waitUntil(t, state, "B offered the promised files", func() bool { return len(remoteB.offeredSources()) > 0 })
	waitUntil(t, state, "the paste chord in B", remoteB.pasted)
	offers := remoteB.offeredSources()
	if len(offers) != 1 || len(offers[0]) != 1 {
		t.Fatalf("B was offered %v, want the one promised file", offers)
	}
	if body := readSourceFile(t, offers[0][0]); body != "hello" {
		t.Fatalf("the offered file read %q, want hello", body)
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

// A promised file whose bytes cannot be read refuses only its own content: the
// other promised files still reach the other host, and the source is read
// only when the target takes the bytes.
func TestCrossHostPromiseRefusesUnreadableFile(t *testing.T) {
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
	waitUntil(t, state, "B offered the promised files", func() bool { return len(remoteB.offeredSources()) > 0 })
	offers := remoteB.offeredSources()
	if len(offers) != 1 || len(offers[0]) != 2 {
		t.Fatalf("B was offered %v, want both promised files", offers)
	}
	bad, good := findSource(t, offers[0], "bad"), findSource(t, offers[0], "good")
	reader, err := bad.Open()
	if err != nil {
		t.Fatalf("opening bad: %v", err)
	}
	if _, err := io.ReadAll(reader); err == nil {
		reader.Close()
		t.Fatal("the unreadable file was read")
	}
	reader.Close()
	if body := readSourceFile(t, good); body != "hello" {
		t.Fatalf("the good file read %q, want hello", body)
	}
}
