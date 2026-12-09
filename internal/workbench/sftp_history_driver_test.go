//go:build darwin || linux || windows

package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
)

func historyDriverClick(t *testing.T, driver *app.Driver, id gfx.ID) {
	t.Helper()
	hit := hitOf(t, driver, id)
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
}

func TestSFTPHistoryNativeListAltAndTextPassThrough(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	view := session.files
	state.navigateSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	historyDriverClick(t, driver, sftpListRowID(t, view.active(), 0))
	if err := driver.Key(gfx.KeyLeft, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	for _, filter := range []bool{false, true} {
		id := hitSFTPPath
		if filter {
			view.filterOpen = true
			id = hitSFTPFilter
			*view.filterInputEditor() = *text.NewEditor("alpha beta")
		} else {
			state.sftpPathInput = true
			*view.pathInput() = *text.NewEditor("alpha beta")
		}
		driver.Resize(1401, 900)
		driver.Resize(1400, 900)
		historyDriverClick(t, driver, contextID(id))
		if err := driver.SelectText(10, 10); err != nil {
			t.Fatal(err)
		}
		before := append([]string(nil), view.history.recent...)
		if err := driver.Key(gfx.KeyLeft, gfx.ModifierAlt); err != nil {
			t.Fatal(err)
		}
		if view.path != "/home/test" || !reflect.DeepEqual(before, view.history.recent) {
			t.Fatal("Option word movement navigated history")
		}
		if editor := state.EditorFor(contextID(id)); editor == nil || editor.Caret() >= 10 {
			t.Fatalf("Option word movement did not reach native input: %v", editor)
		}
	}
	for _, target := range []gfx.ID{state.activeTerminalFocusHit(), contextID(hitSFTPEditor)} {
		if result, ok := state.sftpKey(gfx.KeyEvent{Target: target, Key: gfx.KeyLeft, Modifiers: gfx.ModifierAlt}); ok || result.Handled {
			t.Fatal("history stole terminal/editor key")
		}
	}
	historyDriverClick(t, driver, state.activeTerminalFocusHit())
	shell := fake.shell(t)
	shell.mu.Lock()
	inputBefore := len(shell.input)
	shell.mu.Unlock()
	if err := driver.Key(gfx.KeyRight, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	shell.mu.Lock()
	inputAfter := len(shell.input)
	shell.mu.Unlock()
	if view.path != "/home/test" || inputAfter <= inputBefore {
		t.Fatal("terminal Alt arrow did not stay with terminal")
	}
	state.Click(hitSFTPFilterClear)
	openSFTPTextEditor(t, state, session, "notes.txt")
	driver.Resize(1401, 900)
	historyDriverClick(t, driver, contextID(hitSFTPEditor))
	if err := driver.SelectText(0, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyRight, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	if view.path != "/home/test" || view.editEditor.Caret() == 0 {
		t.Fatal("remote editor Alt word movement navigated history")
	}
}

func historyDriverDoubleClick(t *testing.T, driver *app.Driver, id gfx.ID) {
	t.Helper()
	hit := hitOf(t, driver, id)
	if err := driver.DoubleClick(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
}

func TestSFTPHistoryUnselectedAndBackgroundAltShortcuts(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	view := session.files
	fake.mu.Lock()
	remote := fake.sftp.(*workbenchSFTPRemote)
	remote.entries["/home/test/empty"] = nil
	remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: "empty", mode: os.ModeDir | 0o755})
	fake.mu.Unlock()

	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	// 1. Double click "docs" folder row to navigate into /home/test/docs
	docsIndex := sftpRowIndex(t, view, "docs")
	docsRowID := sftpListRowID(t, view.active(), docsIndex)
	historyDriverDoubleClick(t, driver, docsRowID)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	// 2. Immediately press Alt+Left without any intermediate click
	if err := driver.Key(gfx.KeyLeft, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	// 3. Double click "docs" again, then click list background (whitespace, unselecting rows)
	docsIndex = sftpRowIndex(t, view, "docs")
	docsRowID = sftpListRowID(t, view.active(), docsIndex)
	historyDriverDoubleClick(t, driver, docsRowID)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	historyDriverClick(t, driver, contextID(hitSFTPListBackground))

	// Alt+Left navigates Back to /home/test
	if err := driver.Key(gfx.KeyLeft, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	// 4. Click column header and Alt+Right navigates Forward to /home/test/docs
	historyDriverClick(t, driver, contextID(hitSFTPColumnList.At(0)))
	if err := driver.Key(gfx.KeyRight, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	// 5. Navigate to empty directory where there are no rows to select
	state.navigateSFTPDirectory(view, "/home/test/empty")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/empty" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if len(view.active().rows) != 0 {
		t.Fatalf("expected empty directory, got %d rows", len(view.active().rows))
	}
	historyDriverClick(t, driver, contextID(hitSFTPListBackground))
	if err := driver.Key(gfx.KeyLeft, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	// 6. Local directory panel history with background click
	state.toggleSFTPPane(view)
	localDirA, localDirB := t.TempDir(), t.TempDir()
	state.navigateLocalDirectory(view, localDirA)
	state.navigateLocalDirectory(view, localDirB)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	historyDriverClick(t, driver, contextID(hitSFTPListBackground))
	if err := driver.Key(gfx.KeyLeft, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	if view.lfolder.path != localDirA {
		t.Fatalf("local pane history back failed: got %q want %q", view.lfolder.path, localDirA)
	}
}

func TestSFTPHistoryNativeHideReopenSessionLifetime(t *testing.T) {
	for _, transferred := range []bool{false, true} {
		t.Run(map[bool]string{false: "idle", true: "transfer-kept"}[transferred], func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			view := session.files
			localA, localB := t.TempDir(), t.TempDir()
			state.navigateLocalDirectory(view, localA)
			state.navigateLocalDirectory(view, localB)
			state.navigateSFTPDirectory(view, "/home/test/docs")
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
			if transferred {
				view.worker.QueueDownload("/home/test/notes.txt", filepath.Join(t.TempDir(), "notes"), false, 0)
				waitTransfersDone(t, state, session, 1)
			}
			before := append([]string(nil), view.history.recent...)
			driver := sftpPathFocusDriver(t, state)
			historyDriverClick(t, driver, contextID(hitSFTPClose))
			if !transferred && session.files != nil {
				t.Fatal("idle worker retained for history")
			}
			if transferred && session.files != view {
				t.Fatal("transfer-owned browser lost")
			}
			historyDriverClick(t, driver, hitSFTPOpen)
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy })
			if len(session.files.history.entries) != 2 || !reflect.DeepEqual(before, session.files.history.recent) {
				t.Fatal("same-session pane hide lost browsing history")
			}
			state.toggleSFTPPane(session.files)
			if session.files.lfolder.path != localB || len(session.files.lfolder.history.entries) != 2 {
				t.Fatal("hide/reopen lost independent local path/history")
			}
			state.toggleSFTPPane(session.files)
			if !state.navigateSFTPHistory(session.files, false, -1) {
				t.Fatal("reopened history cannot go Back")
			}
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
		})
	}
}

func TestSFTPHistoryMoreMenusExposeRecentFullPathHints(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.navigateSFTPDirectory(session.files, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	driver := sftpPathFocusDriver(t, state)
	historyDriverClick(t, driver, contextID(hitSFTPHeaderMore))
	foundBack, foundRecent := false, false
	for _, hit := range driver.Snapshot().Hits {
		foundBack = foundBack || hit.Role == gfx.RoleMenuItem && strings.HasPrefix(hit.Label, state.messages.Tools.FilesBack)
		foundRecent = foundRecent || hit.Role == gfx.RoleMenuItem && hit.Label == "/home/test"
	}
	if !foundBack || !foundRecent {
		t.Fatalf("history More menu missing Back/full recent Hint: %v/%v", foundBack, foundRecent)
	}
	if err := driver.Key(gfx.KeyEnd, 0); err != nil {
		t.Fatal(err)
	}
	focused := driver.Snapshot().Focused
	focusedLabel := ""
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == focused {
			focusedLabel = hit.Label
		}
	}
	if !strings.HasPrefix(focusedLabel, state.messages.SFTPWindow.CalculateDirectorySize) {
		t.Fatalf("sidebar history More menu lost native keyboard scrolling/focus: got %v (%q) want %q", focused, focusedLabel, state.messages.SFTPWindow.CalculateDirectorySize)
	}
}

func TestSFTPWindowHistoryNativeRestoreAndIndependentMenus(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1.25)
	preview := host.windows[0].view
	state.activeSessionID = 0
	for i := 0; i < 70; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("row-%03d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	w.refresh(true)
	folder := &w.view.lfolder
	folder.selectRow(28, 0)
	folder.first = 20
	w.ui.offset[0] = 20 * sftpRowHeight
	name, top, anchor := folder.rows[28].entry.Name, folder.rows[20].entry.Name, folder.rows[folder.anchor].entry.Name
	away := t.TempDir()
	w.navigate(true, away)
	preview.Resize(900, 600)
	dualClickID(t, preview, sftpWindowMore[0])
	dualClickMenuLabel(t, preview, w.headerMenuRowLabel(0, sftpWindowHistoryBack[0]))
	dualWait(t, state, w, preview, func() bool { return w.view.lfolder.path == dir && w.pendingLocal == "" })
	w.wake()
	preview.Rest()
	if folder.rows[folder.first].entry.Name != top || folder.selected < 0 || folder.rows[folder.selected].entry.Name != name || folder.anchor < 0 || folder.rows[folder.anchor].entry.Name != anchor || !folder.rows[folder.selected].selected || w.ui.offset[0] != float32(folder.first)*sftpRowHeight {
		t.Fatal("detached wake/paint lost named place restoration")
	}
	remoteBefore := append([]string(nil), w.view.history.recent...)
	state.sftpRenameSelectedOnClick = true
	dualClickID(t, preview, dualRow(t, w, true, name))
	if w.view.rename == nil || preview.Snapshot().Focused != hitSFTPInlineRename {
		t.Fatal("clicking the selected file did not open its rename field")
	}
	if err := preview.Driver().Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	rowID := folder.listRowsScope.At(sftpRowNameIndex(folder.rows, name))
	if rowID.IsZero() || w.view.rename != nil || preview.Snapshot().Focused != rowID {
		t.Fatal("Escape did not return focus to the visible file row")
	}
	if err := preview.Driver().Key(gfx.KeyRight, gfx.ModifierAlt); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, preview, func() bool { return folder.path == away })
	if !reflect.DeepEqual(remoteBefore, w.view.history.recent) {
		t.Fatal("local native history changed remote side")
	}
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		state.setLanguage(language)
		preview.Resize(640, 600)
		dualClickID(t, preview, sftpWindowMore[0])
		if err := preview.Rest(); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, hit := range preview.Snapshot().Hits {
			found = found || hit.Role == gfx.RoleMenuItem && hit.Label == dir
		}
		if !found {
			t.Fatal("detached narrow menu lost full path hint")
		}
		if output := os.Getenv("MOTTY_SFTP_HISTORY_SCREENSHOTS"); output != "" {
			os.MkdirAll(output, 0700)
			if err := preview.Screenshot(filepath.Join(output, fmt.Sprintf("history-window-%s-narrow.png", language))); err != nil {
				t.Fatal(err)
			}
		}
		if err := preview.Driver().Key(gfx.KeyEscape, 0); err != nil {
			t.Fatal(err)
		}
		if w.headerMenuOpen() {
			t.Fatal("Escape did not close history More menu")
		}
	}
}

func TestSFTPHistorySteadyPaintBudget(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	for i := 0; i < 10; i++ {
		session.files.history.touch(fmt.Sprintf("/history/path-%d", i))
	}
	for _, open := range []bool{false, true} {
		session.files.headerMenuOpen = open
		var canvas gfx.Canvas
		size := gfx.Size{Width: 1400, Height: 900}
		state.Paint(&canvas, size)
		allocs := testing.AllocsPerRun(30, func() { canvas.Reset(); state.Paint(&canvas, size) })
		// A closed page allocates nothing. An open page menu is declared through
		// the page, which keeps its item state; keep that cost bounded and
		// constant rather than zero (measured 2026-11-18: ~520 objects a paint).
		if !open && allocs != 0 {
			t.Fatalf("sidebar history menu closed allocations=%v", allocs)
		}
		if open && allocs > 1024 {
			t.Fatalf("sidebar history menu open allocations=%v", allocs)
		}
	}
	_, w, _, _, _ := dualSFTPFixture(t, 1)
	for i := 0; i < 10; i++ {
		w.view.lfolder.history.touch(fmt.Sprintf("/history/path-%d", i))
	}
	w.view.lfolder.headerMenuOpen = true
	var canvas gfx.Canvas
	w.paint(&canvas, gfx.Size{Width: 900, Height: 640})
	// The More menu is a page menu now; it paints its rows over the window.
	found := false
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && hit.Label == "/history/path-9" {
			found = true
		}
	}
	if !found {
		t.Fatal("the detached window's More menu did not paint its history")
	}
}

func TestSFTPHistoryBackgroundMenuCannotStealModalInput(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	driver := sftpPathFocusDriver(t, state)
	historyDriverClick(t, driver, contextID(hitSFTPHeaderMore))
	state.openHostDialog()
	driver.Resize(1401, 900)
	historyDriverClick(t, driver, hitDialogLabel)
	if err := driver.Key(gfx.KeyDown, 0); err != nil {
		t.Fatal(err)
	}
	if driver.Snapshot().Focused != hitDialogLabel {
		t.Fatal("background history menu stole modal arrow focus")
	}
	if result := state.Key(gfx.KeyEvent{Target: hitDialogLabel, Text: "f"}); !result.Focus.IsZero() {
		t.Fatal("background history menu captured modal typed key")
	}
	if err := driver.Type("f"); err != nil {
		t.Fatal(err)
	}
	if state.editor.label.String() != "f" {
		t.Fatal("background history menu stole modal typing")
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalNone {
		t.Fatal("background history menu stole modal Escape")
	}
}

func TestSFTPHistoryBackgroundMenuCannotStealTransferCenterInput(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	driver := sftpPathFocusDriver(t, state)
	historyDriverClick(t, driver, contextID(hitSFTPHeaderMore))
	state.Click(hitTransferCenter)
	driver.Resize(1401, 900)
	historyDriverClick(t, driver, hitTransfersFilter.At(0))
	for _, event := range []gfx.KeyEvent{{Key: gfx.KeyDown}, {Text: "f"}} {
		if event.Key != 0 {
			driver.Key(event.Key, 0)
		} else {
			if result := state.Key(gfx.KeyEvent{Target: driver.Snapshot().Focused, Text: event.Text}); !result.Focus.IsZero() {
				t.Fatal("background history menu captured transfer center typed key")
			}
		}
		if driver.Snapshot().Focused != hitTransfersFilter.At(0) {
			t.Fatal("background history menu stole transfer center input")
		}
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if state.transfers.open {
		t.Fatal("background history menu stole transfer center Escape")
	}
}

func TestSFTPHistorySidebarNarrowVisual(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		t.Run(string(language), func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			state.setLanguage(language)
			state.setAppearance(appearanceLight)
			state.navigateSFTPDirectory(session.files, "/home/test/docs")
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy })
			preview, err := headless.Open(app.Config{Title: "History", Width: 1100, Height: 640, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize}, nil, headless.Options{Scale: 1.25})
			if err != nil {
				t.Fatal(err)
			}
			defer preview.Close()
			dualClickID(t, preview, contextID(hitSFTPHeaderMore))
			if err := preview.Rest(); err != nil {
				t.Fatal(err)
			}
			dualHitLabel(t, preview, state.messages.Tools.FilesBack)
			if output := os.Getenv("MOTTY_SFTP_HISTORY_SCREENSHOTS"); output != "" {
				os.MkdirAll(output, 0700)
				if err := preview.Screenshot(filepath.Join(output, fmt.Sprintf("history-sidebar-%s-light-narrow.png", language))); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestSFTPUpRevealsTheDirectoryJustLeft(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	historyDriverDoubleClick(t, driver, sftpListRowID(t, view.active(), sftpRowIndex(t, view, "docs")))
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	historyDriverClick(t, driver, contextID(hitSFTPUp))
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" && len(v.prefetching) == 0 })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	docs := sftpRowIndex(t, view, "docs")
	if view.selected != docs || !view.rows[docs].selected {
		t.Fatalf("Up selected row %d, want docs at %d", view.selected, docs)
	}
	hitOf(t, driver, sftpListRowID(t, view.active(), docs))
}

func TestSFTPUpScrollsToTheDirectoryJustLeft(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	const parent = "/long-parent"
	const child = "zz-tail"
	entries := make([]os.FileInfo, 0, 81)
	for i := range 80 {
		entries = append(entries, workbenchFileInfo{name: fmt.Sprintf("dir-%02d", i), mode: os.ModeDir | 0755})
	}
	entries = append(entries, workbenchFileInfo{name: child, mode: os.ModeDir | 0755})
	remote.mu.Lock()
	remote.entries[parent] = entries
	remote.entries[parent+"/"+child] = nil
	remote.mu.Unlock()

	state.navigateSFTPDirectory(view, parent+"/"+child)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == parent+"/"+child })
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	historyDriverClick(t, driver, contextID(hitSFTPUp))
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == parent })
	// waitSFTP accepts the result directly; repaint the driver to inspect it.
	if err := driver.Resize(1401, 900); err != nil {
		t.Fatal(err)
	}
	index := sftpRowIndex(t, view, child)
	if view.scrollOffset <= 0 || view.selected != index {
		t.Fatalf("Up did not scroll to the selected directory: offset=%g selected=%d want=%d", view.scrollOffset, view.selected, index)
	}
	hitOf(t, driver, sftpListRowID(t, view.active(), index))
}
