package workbench

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

type fileCopyDesktop struct {
	*promisingDesktop
	first, version              uint64
	listPending, invalidated    bool
	repeat                      bool
	localOffers                 uint64
	offerPending, offerAccepted bool
}

func (remote *fileCopyDesktop) ClipboardFileVersions() (uint64, uint64) {
	if remote.first != 0 {
		return remote.first, remote.version
	}
	return remote.version, remote.version
}

func (remote *fileCopyDesktop) ClipboardOfferStatus() desktop.ClipboardOfferStatus {
	first, version := remote.ClipboardFileVersions()
	status := desktop.ClipboardOfferStatus{
		Version: version + remote.localOffers, RemoteVersion: version, FileOfferStart: first, Ready: true,
		HasFiles: remote.hasList || remote.listPending, FileListPending: remote.listPending,
		Pending: remote.offerPending, Accepted: remote.offerAccepted,
	}
	if remote.repeat {
		remote.repeat = false
		remote.first = remote.version
		remote.version++
	}
	return status
}
func (remote *fileCopyDesktop) InvalidateClipboardReads() { remote.invalidated = true }
func (remote *fileCopyDesktop) deliverList(size int64) {
	remote.list = desktop.ClipboardFileList{Version: 41, Files: []desktop.FileListing{{Name: "file", Size: size}}}
	remote.hasList = true
}

func TestDesktopFileCopyFocus(t *testing.T) {
	for _, mode := range []string{
		"foreground", "list in flight", "shortcut in flight", "download in flight", "return during download",
		"new local copy", "local notification", "new server copy", "background list", "background then return",
		"other window", "other tab", "release keyboard", "sharing off", "expired shortcut", "intervening announcement",
		"shortcut then return", "no native sequence", "large file", "local before list", "local before blur", "new copy after return",
	} {
		t.Run(mode, func(t *testing.T) {
			remote := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
			sequence := uint32(12)
			if mode == "no native sequence" {
				sequence = 0
			}
			paths := copiedFiles(t, "file")
			var clipboard []string
			writes := 0
			state, session := fileDesktopState(t, remote, true, Options{
				ClipboardFilePromises: func() bool { return false },
				ClipboardFiles:        func() ([]string, error) { return clipboard, nil },
				SetClipboardFiles:     func(p []string) error { writes++; clipboard = slices.Clone(p); sequence++; return nil },
			})
			state.options.ClipboardSequence = func() uint32 { return sequence }
			window := state.WindowConfig(app.Config{})
			window.OnActivate()
			state.Wake()
			want := false
			size := int64(1024)
			switch mode {
			case "shortcut in flight", "shortcut then return", "expired shortcut", "intervening announcement", "local before blur":
				state.desktopKey(session, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
				if mode == "expired shortcut" {
					session.desk.files.receive.deadline = time.Now().Add(-time.Second)
				}
				if mode == "intervening announcement" {
					remote.version++
				}
				if mode == "local before blur" {
					sequence++
				}
				window.OnDeactivate()
				want = mode == "shortcut in flight"
			case "new copy after return":
				window.OnDeactivate()
				window.OnActivate()
				want = true
			case "background list", "background then return":
				window.OnDeactivate()
			}
			remote.version++
			if mode == "shortcut then return" {
				// Empty format list followed by two file announcements.
				remote.first = remote.version
				remote.version += 2
			}
			switch mode {
			case "local before list":
				window.OnDeactivate()
				sequence++
			case "list in flight":
				window.OnDeactivate()
				want = true
			case "background then return":
				window.OnActivate()
				state.Wake()
			case "large file":
				size = autoReceiveBytes + 1
			}
			remote.deliverList(size)
			state.Wake()
			if mode == "large file" {
				if !session.desk.pendingRemoteFiles() || len(remote.downloadedVersions()) != 0 {
					t.Fatal("large copy did not wait for confirmation")
				}
				state.clickDesktopReceiveAccept(hitDesktopReceiveAcceptFor.At(int(session.ID)))
				want = true
			}
			switch mode {
			case "shortcut then return":
				window.OnActivate()
				state.Wake()
				want = true
			case "foreground":
				want = true
			case "download in flight", "return during download", "large file":
				window.OnDeactivate()
				want = true
				if mode == "return during download" {
					window.OnActivate()
					state.Wake()
				}
			case "new local copy":
				window.OnDeactivate()
				sequence++ // watcher suspended
			case "local notification":
				window.OnDeactivate()
				state.ClipboardChanged()
			case "new server copy":
				remote.version++
			case "other tab":
				// Switching to another host's tab keeps the copy the user made
				// active; a copy made in that tab would change the clipboard.
				state.activeSessionID++
				state.Wake()
				state.activeSessionID--
				want = true
			case "other window":
				// Switching windows is like leaving for another application: the
				// copy in flight still lands unless that window copies something.
				group := NewGroup()
				state.options.Group = group
				group.join(state)
				other := newTestState(t, Options{Group: group})
				window.OnDeactivate()
				other.WindowConfig(app.Config{}).OnActivate()
				want = true
			case "release keyboard":
				state.toggleCapture(session.desk)
			case "sharing off":
				state.toggleDesktopClipboard(session)
			case "no native sequence":
				window.OnDeactivate()
			}
			switch mode {
			case "background list", "background then return", "expired shortcut", "intervening announcement", "local before list", "local before blur":
				if len(remote.downloadedVersions()) != 0 || !slices.Equal(remote.releasedVersions(), []uint64{41}) {
					t.Fatalf("downloads %v releases %v", remote.downloadedVersions(), remote.releasedVersions())
				}
				return
			}
			if !slices.Equal(remote.downloadedVersions(), []uint64{41}) {
				t.Fatalf("downloads %v, want one download of list 41", remote.downloadedVersions())
			}
			remote.received = []desktop.ReceivedFiles{{Paths: paths, Files: 1}}
			state.Wake()
			if (writes == 1) != want || writes > 1 || want && !slices.Equal(clipboard, paths) {
				t.Fatalf("writes=%d clipboard=%v want file=%v", writes, clipboard, want)
			}
			if state.windowInactive {
				window.OnActivate()
				state.Wake()
			}
			if writes > 1 || !want && writes != 0 || len(remote.offered()) > 0 {
				t.Fatal("late publication or echo after returning")
			}
		})
	}
}

func TestRDPFileConfirmationBeforeDownloadOrClipboardPromise(t *testing.T) {
	for _, promises := range []bool{false, true} {
		remote := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
		published := false
		state, session := fileDesktopState(t, remote, true, Options{
			ClipboardFilePromises: func() bool { return promises },
			SetClipboardFilePromises: func([]app.FilePromise, func()) error {
				published = true
				return nil
			},
		})
		state.WindowConfig(app.Config{}).OnActivate()
		state.Wake()
		state.activeSection = sectionSettings
		if !state.clickSettings(hitSettingsRDPConfirmFiles) || !state.snapshot().RDPConfirmFiles {
			t.Fatal("confirming RDP file offers was not saved")
		}
		state.activeSection = sectionTerminal
		remote.version++
		remote.deliverList(1024)
		state.Wake()
		if published || len(remote.downloadedVersions()) != 0 || !session.desk.pendingRemoteFiles() {
			t.Fatalf("promises=%t: expected a pending offer without publishing or downloading", promises)
		}
		state.clickDesktopReceiveAccept(hitDesktopReceiveAcceptFor.At(int(session.ID)))
		if !slices.Equal(remote.downloadedVersions(), []uint64{41}) || session.desk.pendingRemoteFiles() {
			t.Fatalf("promises=%t: expected one download after confirmation", promises)
		}
	}
}

// A notification for the previous write may arrive at any point during
// the next copy. A real or unverified change must still stop it.
func TestRDPDelayedFileWriteNotification(t *testing.T) {
	for _, tc := range []struct{ at, blocker string }{
		{"request", ""}, {"list", ""}, {"confirmation", ""}, {"download", ""},
		{"request", "local copy"}, {"request", "unrelated request"},
		{"download", "recopied paths"}, {"download", "two notifications"}, {"download", "lost focus"},
		{"download", "no sequence"}, {"download", "unverified paths"},
	} {
		t.Run(tc.at+"/"+tc.blocker, func(t *testing.T) {
			remote := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
			clipboard := &clipboardFilesFixture{}
			options := clipboard.options(false)
			if tc.blocker == "no sequence" {
				options.ClipboardSequence = func() uint32 { return 0 }
			}
			state, session := singleHostWindow(t, "Win", remote, options)
			state.rdpConfirmFiles = true
			window := state.WindowConfig(app.Config{})
			window.OnActivate()
			state.Wake()
			first, second := copiedFiles(t, "report.bin"), copiedFiles(t, "other.bin")
			remote.version++
			remote.deliverList(1024)
			state.Wake()
			accept := hitDesktopReceiveAcceptFor.At(int(session.ID))
			state.clickDesktopReceiveAccept(accept)
			if tc.blocker == "unverified paths" {
				state.options.ClipboardFiles = func() ([]string, error) { return nil, app.ErrNoFiles }
			}
			remote.received = []desktop.ReceivedFiles{{Paths: first, Files: 1}}
			state.Wake()
			state.options.ClipboardFiles = options.ClipboardFiles
			if !slices.Equal(clipboard.files(), first) {
				t.Fatal("missing first download")
			}

			state.desktopKey(session, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
			remote.version++
			if tc.at == "request" {
				remote.listPending = tc.blocker != "unrelated request"
				if tc.blocker == "local copy" {
					if err := options.SetClipboardText("local"); err != nil {
						t.Fatal(err)
					}
				}
				state.ClipboardChanged()
				state.Wake()
				if remote.invalidated != (tc.blocker != "") {
					t.Fatalf("clipboard reads invalidated = %t", remote.invalidated)
				}
				if remote.invalidated {
					return
				}
			}
			if tc.at == "list" {
				state.ClipboardChanged()
			}
			remote.listPending = false
			remote.deliverList(1024)
			remote.list.Version = 42
			state.Wake()
			if !session.desk.pendingRemoteFiles() || !slices.Equal(remote.downloadedVersions(), []uint64{41}) {
				t.Fatal("the second copy did not wait for confirmation")
			}
			if tc.at == "confirmation" {
				state.ClipboardChanged()
				state.Wake()
			}
			state.clickDesktopReceiveAccept(accept)
			if got := remote.downloadedVersions(); !slices.Equal(got, []uint64{41, 42}) {
				t.Fatalf("expected both confirmed downloads, got %v", got)
			}

			switch tc.blocker {
			case "recopied paths":
				if err := options.SetClipboardFiles(first); err != nil {
					t.Fatal(err)
				}
			case "two notifications":
				state.ClipboardChanged()
			case "lost focus":
				window.OnDeactivate()
			}
			if tc.at == "download" {
				state.ClipboardChanged()
			}
			remote.received = []desktop.ReceivedFiles{{Paths: second, Files: 1}}
			state.Wake()
			want := second
			if tc.blocker != "" {
				want = first
			}
			if got := clipboard.files(); !slices.Equal(got, want) {
				t.Fatalf("clipboard = %v, want %v", got, want)
			}
		})
	}
}

func TestRDPFileNotificationWithResolvedStagingDirectory(t *testing.T) {
	paths := copiedFiles(t, "a.txt", "b.txt")
	stage := filepath.Dir(paths[0])
	link := filepath.Join(t.TempDir(), "temp")
	requireWorkbenchSymlink(t, filepath.Dir(stage), link)
	staged := make([]string, len(paths))
	for i, path := range paths {
		staged[i] = filepath.Join(link, filepath.Base(stage), filepath.Base(path))
		resolved, err := filepath.EvalSymlinks(staged[i])
		if err != nil {
			t.Fatal(err)
		}
		paths[i] = resolved
	}
	other := copiedFiles(t, "b.txt")
	for _, tc := range []struct {
		name             string
		staged, reported []string
		accept           bool
	}{
		{"resolved", staged, paths, true},
		{"link only on clipboard", paths, staged, false},
		{"other directory", staged, []string{paths[0], other[0]}, false},
		{"reordered", staged, []string{paths[1], paths[0]}, false},
		{"partial", staged, paths[:1], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
			clipboard := &clipboardFilesFixture{}
			state, session := singleHostWindow(t, "Win", remote, clipboard.options(false))
			state.WindowConfig(app.Config{}).OnActivate()
			state.Wake()
			state.options.ClipboardFiles = func() ([]string, error) { return tc.reported, nil }
			state.receiveDesktopFiles(session.desk, desktop.ReceivedFiles{Paths: tc.staged, Files: len(tc.staged)})
			remote.version++
			state.ClipboardChanged()
			if got := state.acceptFileList(session.desk); got != tc.accept {
				t.Fatalf("accepted next file list = %t, want %t", got, tc.accept)
			}
		})
	}
}

func TestRDPDelayedFilePromiseNotification(t *testing.T) {
	for _, released := range []bool{false, true} {
		remote := &fileCopyDesktop{promisingDesktop: newPromisingDesktop(), version: 5}
		clipboard := &clipboardFilesFixture{}
		options := clipboard.options(true)
		var release func()
		var names []string
		options.SetClipboardFilePromises = func(files []app.FilePromise, onRelease func()) error {
			clipboard.seq++
			names = append(names, files[0].Name)
			release = onRelease
			return nil
		}
		state, session := singleHostWindow(t, "Win", remote, options)
		state.WindowConfig(app.Config{}).OnActivate()
		state.Wake()
		deliverFiles(remote, []desktop.FileListing{{Name: "first", Size: 3}}, nil)
		state.Wake()
		if release == nil {
			t.Fatal("missing first promise")
		}
		state.desktopKey(session, gfx.KeyEvent{Text: "c", Modifiers: gfx.ModifierControl})
		want := []string{"first", "second"}
		if released {
			release()
			want = want[:1]
		}
		state.ClipboardChanged()
		deliverFiles(remote, []desktop.FileListing{{Name: "second", Size: 3}}, nil)
		remote.list.Version = 42
		state.Wake()
		if !slices.Equal(names, want) || len(remote.promisedReads()) != 0 || len(remote.downloadedVersions()) != 0 {
			t.Fatalf("released=%t: promises=%v want %v, reads=%v downloads=%v", released, names, want, remote.promisedReads(), remote.downloadedVersions())
		}
	}
}
