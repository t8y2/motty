package workbench

import (
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

type fileCopyDesktop struct {
	*promisingDesktop
	first, version uint64
}

func (remote *fileCopyDesktop) ClipboardFileVersions() (uint64, uint64) {
	if remote.first != 0 {
		return remote.first, remote.version
	}
	return remote.version, remote.version
}

func (remote *fileCopyDesktop) ClipboardOfferStatus() desktop.ClipboardOfferStatus {
	return desktop.ClipboardOfferStatus{Version: remote.version, Ready: true}
}
func (remote *fileCopyDesktop) InvalidateClipboardReads() {}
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
