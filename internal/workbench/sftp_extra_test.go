package workbench

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/sftpclient"
)

func typeLinkField(t *testing.T, state *State, hit gfx.ID, value string) {
	t.Helper()
	editor := state.EditorFor(hit)
	if editor == nil {
		t.Fatalf("hit %d has no editor", hit)
	}
	editor.Insert(value)
}

func TestSFTPSaveLinkAsReadsAnUnresolvedDanglingLink(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	if err := remote.Symlink("../missing", "/home/test/current"); err != nil {
		t.Fatal(err)
	}
	state.listSFTP(view, view.path)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		for _, row := range view.rows {
			if row.entry.Name == "current" && row.entry.LinkBroken {
				return true
			}
		}
		return false
	})
	clickSFTPRow(t, state, view, "current")
	view.rows[sftpRowIndex(t, view, "current")].entry.LinkTarget = ""
	edit := hitSFTPSaveLinkAs
	if !sftpMenuRowIDs(state.sftpMenuRows(session, view))[edit] {
		t.Fatal("a remote dangling symlink should offer Save symbolic link as")
	}
	state.Click(edit)
	waitSFTP(t, state, session, func(view *sftpView) bool { return view.dialog == sftpDialogSymlink })
	if view.dialogEditor.String() != "current" || view.dialogEditor2.String() != "../missing" {
		t.Fatalf("link fields: %q -> %q", view.dialogEditor.String(), view.dialogEditor2.String())
	}
	view.dialogEditor2 = *text.NewEditor("../changed")
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogSymlink || view.dialogError != state.messages.Tools.LinkErrorSameName {
		t.Fatalf("saving over the original was accepted: dialog %d, error %q", view.dialog, view.dialogError)
	}
}

func TestSFTPSaveLinkAsPreservesUnchangedTargetBytes(t *testing.T) {
	for _, encoding := range []string{"UTF-8", "GBK"} {
		t.Run(encoding, func(t *testing.T) {
			state, session, _, remote := openTestSFTP(t)
			session.host.Encoding = encoding
			view := session.files
			const original = "../archive/\xff\xfe.log"
			if err := remote.Symlink(original, "/home/test/current"); err != nil {
				t.Fatal(err)
			}
			state.listSFTP(view, view.path)
			waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 3 })
			clickSFTPRow(t, state, view, "current")
			state.Click(hitSFTPSaveLinkAs)
			waitSFTP(t, state, session, func(view *sftpView) bool { return view.dialog == sftpDialogSymlink })
			if got := view.dialogEditor2.String(); got != "../archive/\ufffd\ufffd.log" {
				t.Fatalf("target field = %q, want the readable form of %q", got, original)
			}

			view.dialogEditor = *text.NewEditor("copy")
			state.Click(hitSFTPDialogSubmit)
			if view.dialog != sftpDialogNone {
				t.Fatalf("unchanged target refused: %q", view.dialogError)
			}
			waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
			got, err := remote.ReadLink("/home/test/copy")
			if err != nil || got != original {
				t.Fatalf("saved target bytes = % x, %v, want % x", got, err, original)
			}
		})
	}
}

func TestDetachedSFTPSavesLinkUnderNewNameWithRelativeTarget(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1)
	window := host.windows[0].view
	if err := remote.Symlink("notes.txt", "/home/test/latest"); err != nil {
		t.Fatal(err)
	}
	w.refresh(false)
	dualWait(t, state, w, window, func() bool { return !w.view.busy && len(w.folder(false).rows) == 3 })
	dualClickID(t, window, dualRow(t, w, false, "latest"))
	id := sftpWindowMenuActions.At(sftpWindowActionIndex(hitSFTPSaveLinkAs))
	if w.windowMenuRowLabel(id) == "" {
		t.Fatal("the remote link has no Save as action")
	}
	w.clickFileMenuAction(id)
	dualWait(t, state, w, window, func() bool { return w.view.dialog == sftpDialogSymlink })
	if _, ok := snapshotButton(window.Snapshot(), state.messages.FileWindow.Save); !ok {
		t.Fatal("the link dialog should have a Save button")
	}
	w.view.dialogEditor = *text.NewEditor("renamed")
	w.view.dialogEditor2 = *text.NewEditor("../new target")
	// The remote pane can follow the terminal into another directory while
	// the fields are open. Save must still address the link we opened.
	w.view.path = "/home/test/docs"
	w.click(hitSFTPDialogSubmit)
	dualWait(t, state, w, window, func() bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return !w.view.busy && remote.links["/home/test/renamed"] == "../new target"
	})
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.links["/home/test/latest"] != "notes.txt" || string(remote.files["/home/test/notes.txt"]) != "hello world" {
		t.Fatal("saving a new link changed the original link or its target")
	}
}

func TestNewSymbolicLinkIsCreatedListedAndOpensLikeAFolder(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPNewLink)
	if view.dialog != sftpDialogSymlink {
		t.Fatalf("dialog = %d", view.dialog)
	}
	if got := view.dialogEditor2.String(); got != "docs" {
		t.Fatalf("the target should start as the selected item, got %q", got)
	}
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogSymlink || view.dialogError != state.messages.Tools.LinkErrorName {
		t.Fatalf("an unnamed link was accepted: dialog %d, error %q", view.dialog, view.dialogError)
	}
	typeLinkField(t, state, hitSFTPDialogField, "shortcut")
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		if view.busy || view.dialog != sftpDialogNone || len(view.rows) != 3 {
			return false
		}
		// Link metadata arrives in a follow-up after the initial directory rows.
		for _, row := range view.rows {
			if row.entry.Name == "shortcut" {
				return row.entry.IsLink() && row.entry.IsDir() && row.entry.LinkTarget == "docs"
			}
		}
		return false
	})
	remote.mu.Lock()
	target := remote.links["/home/test/shortcut"]
	remote.mu.Unlock()
	if target != "docs" {
		t.Fatalf("link target = %q", target)
	}
	row := view.rows[sftpRowIndex(t, view, "shortcut")]
	if !row.entry.IsLink() || !row.entry.IsDir() || row.entry.LinkTarget != "docs" {
		t.Fatalf("link row = %+v", row.entry)
	}
	// It opens like the folder it points at.
	clickSFTPRow(t, state, view, "shortcut")
	state.Click(hitSFTPOpenEntry)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/shortcut" })
}

// A conflict that still reaches the worker (for example a file created after
// the panel checked the destination) opens a small prompt without changing the
// transfer center's filters or opening its history.
func TestConflictDialogCanSkipWhatExists(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	target := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(target, []byte("mine"), 0o600)
	// A filter or collapsed section must not hide a conflict that needs action.
	state.transfers.filter = transferFilterRunning
	state.transfers.direction = transferUpload
	state.transfers.search.SetText("hidden")
	state.updateTransferSearch()
	state.transfers.groups[transferFilterFailed].collapsed = true
	if _, queued := view.worker.QueueDownload("/home/test/notes.txt", target, false, sftpclient.ExistingFail); !queued {
		t.Fatal("conflict download was not queued")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.conflictPrompt.targets) == 1
	})
	if center := &state.transfers; center.open || center.filter != transferFilterRunning || center.direction != transferUpload || center.query != "hidden" {
		t.Fatalf("conflict changed the center: open=%v status=%d direction=%d query=%q", center.open, center.filter, center.direction, center.query)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitTransferConflictSkipAll); !ok {
		t.Fatal("the conflict prompt has no Skip button")
	}
	state.Click(hitTransferConflictSkipAll)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.dialog == sftpDialogNone && len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	if content, _ := os.ReadFile(target); string(content) != "mine" {
		t.Fatalf("skipping overwrote the file: %q", content)
	}
}
func TestFavoritesAreKeptPerHostSurviveARestartAndOpenTheirFolder(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	browser := sftpPlaceBrowser{owner: state, session: session, view: view}
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPOpenEntry)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	// The panel's star opens the editor on the folder; saving keeps the folder
	// for this host.
	state.Click(hitSFTPBookmarkToggle)
	if !view.bookmark.open || view.bookmark.local || view.bookmark.editing || view.bookmark.fields[2].String() != "/home/test/docs" {
		t.Fatalf("the star did not open the editor on the folder: open=%v local=%v editing=%v fields=%q",
			view.bookmark.open, view.bookmark.local, view.bookmark.editing, view.bookmark.fields[2].String())
	}
	state.Click(hitSFTPBookmarkSave)
	if marks := browser.favorites(false); len(marks) != 1 || marks[0].bookmark.path != "/home/test/docs" || view.bookmark.open {
		t.Fatalf("favorites = %+v", marks)
	}
	// The star says the folder is kept.
	starHint := func() string {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		star, ok := hitByID(&canvas, contextID(hitSFTPBookmarkToggle))
		if !ok {
			t.Fatal("no favorite star")
		}
		return star.Label
	}
	if hint := starHint(); hint != state.messages.SFTPWindow.FavoriteEdit {
		t.Fatalf("the star of a favorited folder says %q", hint)
	}

	// Kept across a restart, for that host only.
	reopened := newTestState(t, state.options)
	if len(reopened.sftpBookmarks) != 1 || reopened.sftpBookmarks[0].host != session.host.CatalogID {
		t.Fatalf("restored favorites = %+v", reopened.sftpBookmarks)
	}

	// Going up and choosing it from the list returns to it.
	state.Click(hitSFTPUp)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test" })
	state.Click(hitSFTPBookmarkList)
	if !view.bookmarksOpen {
		t.Fatal("the list did not open")
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if !containsCanvasHitLabel(&canvas, gfx.RoleMenuItem, "/home/test/docs") {
		t.Fatal("the list has no entry")
	}
	// The list is a popup above the file rows: its text is on a layer over theirs,
	// or the names of the rows under it show through.
	listed := false
	for _, text := range canvas.Texts() {
		if text.Value == "/home/test/docs" {
			listed = true
			if text.Layer == 0 {
				t.Fatalf("the favorite's text is on the page layer, under the file rows")
			}
		}
	}
	if !listed {
		t.Fatal("the favorite is not painted in the list")
	}
	state.Click(hitSFTPBookmarkItemList.At(0))
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	if view.bookmarksOpen {
		t.Fatal("the list stayed open after a choice")
	}

	// The star on the kept folder opens the favorite for editing, where Remove
	// forgets it.
	state.Click(hitSFTPBookmarkToggle)
	if !view.bookmark.open || !view.bookmark.editing {
		t.Fatal("the star on a favorited folder did not open the favorite for editing")
	}
	state.Click(hitSFTPBookmarkRemove)
	if marks := browser.favorites(false); len(marks) != 0 || view.bookmark.open {
		t.Fatalf("favorites after removing = %+v", marks)
	}
	if hint := starHint(); hint != state.messages.SFTPWindow.FavoriteAdd {
		t.Fatalf("the star of a folder without a favorite says %q", hint)
	}
}

func TestBookmarksFromAFileAreCleanedAndBounded(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var saved savedState
	for index := 0; index < 60; index++ {
		saved.SFTPBookmarks = append(saved.SFTPBookmarks, savedBookmark{Host: "h", Path: "/p/" + strings.Repeat("x", index+1)})
	}
	saved.SFTPBookmarks = append(saved.SFTPBookmarks,
		savedBookmark{Host: "", Path: "/no-host"}, savedBookmark{Host: "h2", Path: "relative"}, savedBookmark{Host: "h2", Path: "/a/../b"},
		savedBookmark{Host: "h2", Path: "/b"}, savedBookmark{Host: "h2", Path: "/x\x00y"})
	state.restoreSFTPSettings(saved)
	perHost := map[string]int{}
	for _, mark := range state.sftpBookmarks {
		perHost[mark.host]++
	}
	if perHost["h"] != maxBookmarksPerHost || perHost["h2"] != 1 || perHost[""] != 0 {
		t.Fatalf("per host = %v", perHost)
	}
}

func TestTheFolderTheShellReportsMovesThePanelUnlessTurnedOff(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	view := session.files
	shell := fake.shell(t)
	shell.say("\x1b]7;file://box/home/test/docs\x07")
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })

	state.Click(hitSettingsFollowToggle)
	if !state.sftpFollowOff {
		t.Fatal("following was not turned off")
	}
	state.openSFTPDirectory(view, "/home/test")
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test" })
	shell.say("\x1b]7;file://box/home/test/docs\x1b\\")
	state.Wake()
	time.Sleep(30 * time.Millisecond)
	state.Wake()
	if view.path != "/home/test" {
		t.Fatalf("the panel followed though following is off: %s", view.path)
	}
}

func TestSFTPPanelFollowToggleButtonTogglesTerminalFollow(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	view := session.files
	shell := fake.shell(t)

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	// Verify the button is painted and initially active (follow is on by default)
	if _, ok := hitByID(&canvas, hitSFTPFollowToggle); !ok {
		t.Fatal("hitSFTPFollowToggle button was not painted in panel header")
	}
	var found *barTool
	for i := range state.chrome.sftpPanel.headerTools {
		tool := &state.chrome.sftpPanel.headerTools[i]
		if tool.id == hitSFTPFollowToggle {
			found = tool
			break
		}
	}
	if found == nil {
		t.Fatal("hitSFTPFollowToggle tool was not found in panel headerTools")
	}
	if found.style != iconButtonActive {
		t.Fatalf("expected button style iconButtonActive, got %v", found.style)
	}

	// Follow terminal folder initially works
	shell.say("\x1b]7;file://box/home/test/docs\x07")
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })

	// Click button to turn follow off
	state.Click(hitSFTPFollowToggle)
	if !state.sftpFollowOff {
		t.Fatal("sftpFollowOff should be true after clicking follow toggle button")
	}

	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for i := range state.chrome.sftpPanel.headerTools {
		tool := &state.chrome.sftpPanel.headerTools[i]
		if tool.id == hitSFTPFollowToggle {
			if tool.style != iconButtonQuiet {
				t.Fatalf("expected button style iconButtonQuiet when off, got %v", tool.style)
			}
			break
		}
	}

	// Move panel back manually to /home/test
	state.openSFTPDirectory(view, "/home/test")
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test" })

	// Shell reports docs, but following is off so panel stays at /home/test
	shell.say("\x1b]7;file://box/home/test/docs\x1b\\")
	state.Wake()
	time.Sleep(30 * time.Millisecond)
	state.Wake()
	if view.path != "/home/test" {
		t.Fatalf("panel should not follow when off, but got: %s", view.path)
	}

	// Click follow toggle button again to turn follow on
	state.Click(hitSFTPFollowToggle)
	if state.sftpFollowOff {
		t.Fatal("sftpFollowOff should be false after clicking follow toggle button again")
	}

	// Panel should immediately follow the terminal's working directory (/home/test/docs)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })

	// Test More menu toggle
	state.Click(hitSFTPHeaderMore)
	state.Click(hitSFTPHeaderFollow)
	if !state.sftpFollowOff {
		t.Fatal("sftpFollowOff should be true after clicking hitSFTPHeaderFollow")
	}
}

func TestLocalDoubleClickSettingIsOptInAndSaved(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	if state.sftpLocalDoubleClick != "" {
		t.Fatal("expected the built-in file viewer by default")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvFiles)))
	for _, action := range []string{localDoubleClickUpload, localDoubleClickSystem, ""} {
		clickSettingsChoice(t, state, state.localDoubleClickLabel(action))
		if got := newTestState(t, state.options).sftpLocalDoubleClick; got != action {
			t.Fatalf("restored local double-click action = %q, want %q", got, action)
		}
	}
	clickSettingsChoice(t, state, state.localDoubleClickLabel(localDoubleClickUpload))
	state.Click(hitSettingsRestoreDefaults)
	state.Click(hitFormSubmit)
	if state.sftpLocalDoubleClick != "" || newTestState(t, state.options).sftpLocalDoubleClick != "" {
		t.Fatal("restoring Files defaults must return local double-click to the built-in viewer")
	}
}

func TestFilesSettingsApplyToTheWorkerAndAreSaved(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvFiles)))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 2200})
	for _, id := range []gfx.ID{
		hitSettingsKeepTimesToggle, hitSettingsFollowToggle, hitSettingsFollowSetup,
		hitSettingsConfigureColumns, hitSettingsDownloadDirectory, hitSettingsDownloadAsk,
		hitSettingsReceiveQuiet, hitSettingsSZOverwrite,
	} {
		if _, ok := hitByID(&canvas, id); !ok {
			t.Errorf("settings control %d is not painted", id)
		}
	}
	for _, count := range []int{1, 4} {
		if _, ok := settingsChoiceIn(&canvas, state.settingsParallelLabel(count)); !ok {
			t.Errorf("parallel choice %d is not painted", count)
		}
	}
	var copied string
	state.options.SetClipboardText = func(value string) error { copied = value; return nil }
	downloadDirectory := t.TempDir()
	state.options.OpenDirectory = func(options app.OpenDirectoryOptions) (string, error) {
		if options.Title != state.messages.Tools.FilesDownloadChoose {
			t.Fatalf("download chooser title = %q", options.Title)
		}
		return downloadDirectory, nil
	}
	state.Click(hitSettingsFollowSetup)
	if !strings.Contains(copied, "\\e]7;file://") {
		t.Fatalf("copied %q", copied)
	}
	clickSettingsChoice(t, state, state.settingsParallelLabel(4))
	state.Click(hitSettingsKeepTimesToggle)
	state.Click(hitSettingsConfigureColumns)
	state.Click(hitSFTPColumnSettingsToggles.At(int(sftpColumnSize)))
	state.Click(hitSFTPColumnSettingsClose)
	state.Click(hitSettingsReceiveQuiet)
	if !state.terminalReceiveQuiet {
		t.Fatal("receive-without-asking did not turn on")
	}
	state.Click(hitSettingsDownloadAsk)
	if state.sftpDownloadDirectory != "" || state.terminalReceiveQuiet {
		t.Fatalf("ask-every-time left folder %q and quiet %v", state.sftpDownloadDirectory, state.terminalReceiveQuiet)
	}
	state.Click(hitSettingsDownloadDirectory)
	state.Click(hitSettingsReceiveQuiet)
	if state.szOverwrite {
		t.Fatal("sz overwrite enabled by default")
	}
	state.Click(hitSettingsSZOverwrite)
	saved, _, err := loadState(state.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if saved.SFTPParallel != 4 || saved.SFTPKeepTimes != "off" || saved.SFTPFollow != "" ||
		saved.SFTPColumns != "name:1,size:0,modified:1,owner:0,group:0,permissions:0" || saved.SFTPDownloadDirectory != downloadDirectory ||
		!saved.TerminalReceiveQuiet {
		t.Fatalf("saved = %d %q %q %q %q %v", saved.SFTPParallel, saved.SFTPKeepTimes, saved.SFTPFollow, saved.SFTPColumns, saved.SFTPDownloadDirectory, saved.TerminalReceiveQuiet)
	}
	restarted := newTestState(t, state.options)
	if !restarted.szOverwrite {
		t.Fatal("sz overwrite setting did not survive restart")
	}
	if restarted.sftpParallel != 4 || !restarted.sftpKeepTimesOff || restarted.sftpFollowOff ||
		restarted.sftpColumns.enabled(sftpColumnSize) || !restarted.sftpColumns.enabled(sftpColumnModified) ||
		restarted.sftpDownloadDirectory != downloadDirectory || !restarted.terminalReceiveQuiet {
		t.Fatalf("restored = %d %v %v %+v %q %v", restarted.sftpParallel, restarted.sftpKeepTimesOff, restarted.sftpFollowOff,
			restarted.sftpColumns, restarted.sftpDownloadDirectory, restarted.terminalReceiveQuiet)
	}
	_ = session
}

func TestSFTPColumnSettingsReorderFromTheKeyboardAndSave(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	state.Click(hitSettingsConfigureColumns)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	var row gfx.Hit
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleOption && hit.Label == state.sftpColumnLabel(sftpColumnSize) {
			row = hit
		}
	}
	if row.ID.IsZero() {
		t.Fatal("the size column is not a row of the list")
	}
	result := state.WindowConfig(app.Config{OnKey: state.Key}).OnKey(gfx.KeyEvent{Target: row.ID, Key: gfx.KeyDown, Modifiers: gfx.ModifierAlt})
	if !result.Handled || result.Focus != row.ID {
		t.Fatalf("keyboard move = %+v", result)
	}
	if got, want := state.sftpColumns.String(), "name:1,modified:1,size:1,owner:0,group:0,permissions:0"; got != want {
		t.Fatalf("column order = %q, want %q", got, want)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || saved.SFTPColumns != state.sftpColumns.String() {
		t.Fatalf("saved columns = %q, %v", saved.SFTPColumns, err)
	}
}

func TestExtractCommandsQuoteEverythingAndNeverOverwrite(t *testing.T) {
	command := extractCommand(archiveZip, "/srv/it's here/a b.zip", "/srv/it's here/a b")
	for _, want := range []string{`'/srv/it'\''s here/a b.zip'`, `mkdir -- '/srv/it'\''s here/a b'`, "unzip -q -n --", "exit 17"} {
		if !strings.Contains(command, want) {
			t.Errorf("command %q lacks %q", command, want)
		}
	}
	if got := extractCommand(archiveTar, "/x/y.tar.gz", "/x/y"); !strings.Contains(got, "tar -xf '/x/y.tar.gz'") {
		t.Errorf("tar command = %q", got)
	}
	if extractCommand(archiveNone, "/x", "/y") != "" {
		t.Error("a command for something that is not an archive")
	}
	for name, want := range map[string]archiveKind{"a.zip": archiveZip, "A.ZIP": archiveZip, "b.tar.gz": archiveTar, "c.TGZ": archiveTar, "d.tar.xz": archiveTar, "e.txt": archiveNone, "zip": archiveNone} {
		if got := archiveKindOf(name); got != want {
			t.Errorf("archiveKindOf(%q) = %d, want %d", name, got, want)
		}
	}
	for name, want := range map[string]string{"proj.tar.gz": "proj", "x.tgz": "x", "a.b.zip": "a.b", "plain": "plain"} {
		if got := archiveFolderName(name); got != want {
			t.Errorf("archiveFolderName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestExtractingAnArchiveRunsTheCommandAndRefreshes(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	view := session.files
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: "pack.zip", size: 10, mode: 0o644, when: time.Unix(1_700_000_300, 0)})
	remote.files["/home/test/pack.zip"] = []byte("zip bytes")
	remote.mu.Unlock()
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 3 })

	var ran string
	fake.mu.Lock()
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		ran = command
		remote.mu.Lock()
		remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: "pack", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_400, 0)})
		remote.mu.Unlock()
		return []byte("done"), nil
	}
	fake.mu.Unlock()

	clickSFTPRow(t, state, view, "pack.zip")
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, contextID(hitSFTPExtract)); !ok {
		t.Fatal("no Extract button for an archive")
	}
	state.Click(hitSFTPExtract)
	if view.dialog != sftpDialogExtract || view.dialogEditor.String() != "pack" {
		t.Fatalf("dialog %d, folder %q", view.dialog, view.dialogEditor.String())
	}
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && !view.extracting && len(view.rows) == 4 })
	if !strings.Contains(ran, "'/home/test/pack.zip'") || !strings.Contains(ran, "mkdir -- '/home/test/pack'") {
		t.Fatalf("ran %q", ran)
	}
	if !strings.Contains(view.status, "pack") || view.errorText != "" {
		t.Fatalf("status %q error %q", view.status, view.errorText)
	}
}

func TestAFailedExtractionShowsWhyAndAPlainFileOffersNone(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	view := session.files
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("already exists\n"), errors.New("exit status 17")
	}
	fake.mu.Unlock()
	view.dialogEntry = sftpclient.Entry{Name: "x.tar.gz"}
	view.dialogEditor.Insert("x")
	view.dialog = sftpDialogExtract
	state.submitSFTPExtract(view)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(state.fileNotices.items) > 0 })
	if view.errorText != "" || !strings.Contains(state.fileNotices.items[0].detail, "already exists") {
		t.Fatalf("inline error = %q, global errors = %+v", view.errorText, state.fileNotices.items)
	}
	clickSFTPRow(t, state, view, "notes.txt")
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, contextID(hitSFTPExtract)); ok {
		t.Fatal("Extract is offered for a text file")
	}
}

func TestTheSelectedItemsDetailsNameItsOwnerAndLinkTarget(t *testing.T) {
	state := newTestState(t, testOptions(t))
	line := state.sftpDetails(sftpclient.Entry{Name: "f", Size: 2048, Mode: 0o640, HasOwner: true, UID: 1000, GID: 100, Owner: "ann"})
	for _, want := range []string{"-rw-r-----", "ann:100", "2.0 KB"} {
		if !strings.Contains(line, want) {
			t.Errorf("details %q lack %q", line, want)
		}
	}
	link := state.sftpDetails(sftpclient.Entry{Name: "l", Mode: os.ModeSymlink | 0o777, LinkTarget: "gone", LinkBroken: true})
	if !strings.Contains(link, "→ gone") || !strings.Contains(link, state.messages.Tools.LinkBroken) {
		t.Errorf("link details = %q", link)
	}
}

func TestExtractCurrentCommandQuotesAndRunsInCurrentDirectory(t *testing.T) {
	command := extractCurrentCommand(archiveZip, "/srv/it's here/a b.zip", "/srv/it's here")
	for _, want := range []string{`'/srv/it'\''s here/a b.zip'`, `cd -- '/srv/it'\''s here'`, "unzip -q -n --", "LC_ALL="} {
		if !strings.Contains(command, want) {
			t.Errorf("command %q lacks %q", command, want)
		}
	}
	for _, unwanted := range []string{archiveExists, "mkdir --", "rmdir --"} {
		if strings.Contains(command, unwanted) {
			t.Errorf("direct extract command %q unexpectedly contains %q", command, unwanted)
		}
	}
	if got := extractCurrentCommand(archiveTar, "/x/y.tar.gz", "/x"); !strings.Contains(got, "cd -- '/x' || exit; tar -xf '/x/y.tar.gz'") {
		t.Errorf("tar direct command = %q", got)
	}
	if extractCurrentCommand(archiveNone, "/x", "/y") != "" {
		t.Error("a command for something that is not an archive")
	}

	if runtime.GOOS == "windows" {
		return
	}
	if _, err := exec.LookPath("sh"); err != nil {
		return
	}
	if _, err := exec.LookPath("tar"); err != nil {
		return
	}
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "bundle.tar.gz")
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	payload := []byte("direct extract body\n")
	if err := tw.WriteHeader(&tar.Header{Name: "inside.txt", Mode: 0o644, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command("sh", "-c", extractCurrentCommand(archiveTar, archivePath, dir)).CombinedOutput()
	if err != nil {
		t.Fatalf("direct tar extract failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(dir, "inside.txt"))
	if err != nil || string(got) != string(payload) {
		t.Fatalf("extracted file = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bundle")); !os.IsNotExist(err) {
		t.Fatalf("unexpected wrapper directory created: %v", err)
	}

	badPath := filepath.Join(dir, "bad.tar.gz")
	if err := os.WriteFile(badPath, []byte("not-a-tar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("sh", "-c", extractCurrentCommand(archiveTar, badPath, dir)).Run(); err == nil {
		t.Fatal("corrupt archive unexpectedly succeeded")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("target directory was removed after failed extract: %v", err)
	}
}

func TestExtractingIntoCurrentDirectoryThroughDialogOption(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	view := session.files
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: "pack.zip", size: 10, mode: 0o644, when: time.Unix(1_700_000_300, 0)})
	remote.files["/home/test/pack.zip"] = []byte("zip bytes")
	remote.mu.Unlock()
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 3 })

	var ran string
	fake.mu.Lock()
	fake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
		ran = command
		remote.mu.Lock()
		remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: "extracted.txt", size: 4, mode: 0o644, when: time.Unix(1_700_000_400, 0)})
		remote.mu.Unlock()
		return []byte("done"), nil
	}
	fake.mu.Unlock()

	clickSFTPRow(t, state, view, "pack.zip")
	state.Click(hitSFTPExtract)
	if view.dialog != sftpDialogExtract || view.extractIntoCurrent || view.dialogEditor.String() != "pack" {
		t.Fatalf("dialog=%d direct=%t folder=%q", view.dialog, view.extractIntoCurrent, view.dialogEditor.String())
	}

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	directHit, ok := hitByID(&canvas, hitSFTPExtractDirect)
	if !ok || directHit.Checked {
		t.Fatalf("direct extract checkbox = %+v, ok=%t", directHit, ok)
	}

	// Clearing the folder name while unchecked keeps validation intact.
	app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&view.dialogEditor)
	app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextDeleteBackward}.Apply(&view.dialogEditor)
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogExtract || view.dialogError != state.messages.Tools.ExtractErrorFolder {
		t.Fatalf("empty folder error = %q, dialog=%d", view.dialogError, view.dialog)
	}

	driver := modalEventDriver(t, state)
	clickPaintedHit(t, driver, hitSFTPExtractDirect)
	if !view.extractIntoCurrent || view.dialogError != "" {
		t.Fatalf("direct toggle did not enable or clear error: direct=%t err=%q", view.extractIntoCurrent, view.dialogError)
	}
	if state.EditorFor(hitSFTPDialogField) != nil {
		t.Fatal("disabled folder field still exposed an active editor")
	}

	canvas.Reset()
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	directHit, ok = hitByID(&canvas, hitSFTPExtractDirect)
	if !ok || !directHit.Checked {
		t.Fatalf("direct extract checkbox after click = %+v, ok=%t", directHit, ok)
	}
	fieldHit, ok := hitByID(&canvas, hitSFTPDialogField)
	if !ok || !fieldHit.Disabled {
		t.Fatalf("folder field after checking direct extract = %+v, ok=%t", fieldHit, ok)
	}

	if res := state.Key(gfx.KeyEvent{Target: hitSFTPExtractDirect, Key: gfx.KeyEnter}); !res.Handled {
		t.Fatal("Enter on direct-extract checkbox did not submit")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && !view.extracting && len(view.rows) == 4 })
	if !strings.Contains(ran, "cd -- '/home/test'") || !strings.Contains(ran, "unzip -q -n -- '/home/test/pack.zip'") {
		t.Fatalf("ran %q", ran)
	}
	if strings.Contains(ran, "mkdir --") || strings.Contains(ran, archiveExists) {
		t.Fatalf("direct extract unexpectedly checked/created subfolder: %q", ran)
	}
	if !strings.Contains(view.status, "pack.zip") || !strings.Contains(view.status, "/home/test") || view.errorText != "" {
		t.Fatalf("status=%q error=%q", view.status, view.errorText)
	}

	// Reopening the extract dialog resets direct mode and re-enables the folder field.
	clickSFTPRow(t, state, view, "pack.zip")
	state.Click(hitSFTPExtract)
	if view.extractIntoCurrent || state.EditorFor(hitSFTPDialogField) == nil {
		t.Fatalf("reopened extract dialog retained direct=%t", view.extractIntoCurrent)
	}
}
