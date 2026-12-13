//go:build windows || darwin || linux

package workbench

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

func TestSFTPWindowSortHeadersPreserveSelectionAndRefreshOrder(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1.25)
	view := host.windows[0].view
	entries := []sftpclient.Entry{
		{Name: "z.txt", Size: 10, ModTime: time.Unix(1, 0)},
		{Name: "a.txt", Size: 30, ModTime: time.Unix(3, 0)},
		{Name: "m.txt", Size: 20, ModTime: time.Unix(2, 0)},
		{Name: "folder", Mode: os.ModeDir | 0755},
	}
	for side := range 2 {
		folder := w.folder(side == 0)
		folder.rows = prepareSFTPRows(nil, entries)
		folder.selectRow(2, 0)
		for column := range 3 {
			for click := range 2 {
				view.Rest()
				header := dualHit(t, view, sftpWindowSortHits[side].At(column))
				view.Click(header.X+header.Width/2, header.Y+header.Height/2)
				if folder.rows[0].entry.Name != "folder" {
					t.Fatal("directories must stay first")
				}
				expected := "z.txt"
				if column == 0 {
					expected = "a.txt"
				}
				if w.ui.sort[side].descending {
					if expected == "z.txt" {
						expected = "a.txt"
					} else {
						expected = "z.txt"
					}
				}
				if folder.rows[1].entry.Name != expected {
					t.Fatal("wrong sort", side, column, click, folder.rows[1].entry.Name)
				}
				if folder.rows[folder.selected].entry.Name != "m.txt" || !folder.rows[folder.selected].selected {
					t.Fatal("sort changed selected file")
				}
			}
		}
		if side == 1 {
			order := w.ui.sort[side]
			state.showSFTPListing(w.view, w.view.path, entries)
			if w.ui.sort[side] != order || w.view.rows[1].entry.Name != "a.txt" {
				t.Fatal("refresh lost descending time order")
			}
		}
	}
}

func TestSFTPWindowWheelMatchesPanelAndPreservesPreciseDeltas(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1.5)
	entries := make([]sftpclient.Entry, 1000)
	for i := range entries {
		entries[i].Name = fmt.Sprintf("file-%04d.yml", i)
	}
	w.view.lfolder.rows = prepareSFTPRows(nil, entries)
	w.window.Invalidate()
	host.windows[0].view.Driver().Pump()
	list := w.ui.list[0]
	expected := sftpFolder{rows: w.view.lfolder.rows, visibleRows: w.view.lfolder.visibleRows}
	for _, delta := range []float32{1, 2, 17, 10, 144, -60} {
		event := gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: delta}
		scrollFolder(&expected, event)
		host.windows[0].view.Scroll(event)
		host.windows[0].view.Rest()
		if w.ui.offset[0] != float32(expected.first)*sftpRowHeight {
			t.Fatal("wheel differs from side panel", delta, w.ui.offset[0], expected.first)
		}
	}
	before := w.ui.offset[0]
	w.scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: .25, Precise: true})
	if math.Abs(float64(w.ui.offset[0]-before-.25)) > .001 {
		t.Fatal("precise scroll was rounded")
	}
	w.ui.offset[0] = w.folder(true).listScroll.Max()
	if w.scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: 1, Precise: true}).Repaint {
		t.Fatal("edge scroll requested unnecessary repaint")
	}
}

func TestSFTPWindowKeepsPaneRowKeyboardAndTypeahead(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	view.Driver().Pump()
	view.Rest()
	folder := w.folder(false)
	if len(folder.rows) < 2 || folder.listRowsScope.IsZero() {
		t.Fatalf("remote pane declared %d rows in scope %v", len(folder.rows), folder.listRowsScope)
	}
	folder.selectRow(0, 0)
	row := w.rowID(1, 0)
	down := w.key(gfx.KeyEvent{Target: row, Key: gfx.KeyDown})
	if !down.Handled || folder.selected != 1 {
		t.Fatalf("Down on a pane row = %+v, selected %d", down, folder.selected)
	}
	if down.Focus != w.rowID(1, 1) || !down.FocusVisible {
		t.Fatalf("Down did not focus the next row: %+v", down)
	}
	up := w.key(gfx.KeyEvent{Target: down.Focus, Key: gfx.KeyUp})
	if !up.Handled || folder.selected != 0 {
		t.Fatalf("Up on a pane row = %+v, selected %d", up, folder.selected)
	}
	typeahead := w.shortcut(gfx.KeyEvent{Target: row, Text: "n"})
	if !typeahead.Handled || folder.selected != 1 || folder.rows[1].entry.Name != "notes.txt" {
		t.Fatalf("typeahead = %+v, selected %d", typeahead, folder.selected)
	}
}

func TestSFTPWindowToolbarAndNativeFileActions(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1.5)
	view := host.windows[0].view
	up := dualHit(t, view, sftpWindowUp[1])
	for _, id := range []gfx.ID{hitSFTPWindowUpload, hitSFTPWindowDownload} {
		button := dualHit(t, view, id)
		if button.X >= up.X || button.Y != up.Y {
			t.Fatal("transfer buttons must precede remote up button")
		}
	}
	var canvas gfx.Canvas
	w.paint(&canvas, w.ui.size)
	// The window's own titlebar names the connection; nothing below it may repeat
	// that name.
	named := 0
	for _, text := range canvas.Texts() {
		if text.Value == w.session.Title+" · "+w.session.Address {
			named++
			if text.Bounds.Y < 0 || text.Bounds.Y+text.Bounds.Height > standaloneTitlebarHeight {
				t.Fatalf("connection title painted outside the titlebar: %+v", text.Bounds)
			}
		}
	}
	if named != 1 {
		t.Fatalf("connection title painted %d times, want once in the titlebar", named)
	}
	selectRemote := func(name string) {
		for i := range w.view.rows {
			if w.view.rows[i].entry.Name == name {
				w.view.sftpFolder.selectRow(i, 0)
				return
			}
		}
		t.Fatal("missing", name)
	}
	selectRemote("notes.txt")
	w.fileAction(false, hitSFTPRename)
	view.Driver().Pump()
	view.Rest()
	field := dualHit(t, view, hitSFTPInlineRename)
	view.Click(field.X+20, field.Y+10)
	modifier := gfx.ModifierControl
	if runtime.GOOS == "darwin" {
		modifier = gfx.ModifierMeta
	}
	view.Driver().ShortcutChord(modifier, 'a')
	view.Type("renamed.yml")
	view.Keys("enter")
	dualWait(t, state, w, view, func() bool { return !w.view.busy && remoteText(remote, "/home/test/renamed.yml") == "hello world" })
	selectRemote("renamed.yml")
	w.fileAction(false, hitSFTPChmod)
	app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&w.view.dialogEditor)
	w.view.dialogEditor.Insert("600")
	w.click(hitSFTPDialogSubmit)
	dualWait(t, state, w, view, func() bool { return !w.view.busy })
	selectRemote("renamed.yml")
	if w.view.rows[w.view.selected].entry.Mode.Perm() != 0600 {
		t.Fatal("permissions did not change")
	}
	w.fileAction(false, hitSFTPMove)
	view.Driver().Pump()
	view.Rest()
	field = dualHit(t, view, hitSFTPDialogField)
	view.Click(field.X+20, field.Y+10)
	view.Driver().ShortcutChord(modifier, 'a')
	view.Type("docs")
	view.Keys("enter")
	dualWait(t, state, w, view, func() bool {
		return !w.view.busy && remoteText(remote, "/home/test/docs/renamed.yml") == "hello world"
	})
	w.navigate(false, "/home/test/docs")
	dualWait(t, state, w, view, func() bool { return !w.view.busy && w.view.path == "/home/test/docs" })
	selectRemote("renamed.yml")
	w.fileAction(false, hitSFTPDelete)
	w.click(hitSFTPDialogSubmit)
	dualWait(t, state, w, view, func() bool { return !w.view.busy && remoteText(remote, "/home/test/docs/renamed.yml") == "" })
	w.navigate(false, "/home/test")
	dualWait(t, state, w, view, func() bool { return !w.view.busy && w.view.path == "/home/test" })
	w.session.host.CatalogID = "dual-window-host"
	w.click(hitSFTPBookmarkToggle)
	// The star opens the editor on the server folder, which keeps that path alone.
	if !w.view.bookmark.open || w.view.bookmark.pair || w.view.bookmark.editing {
		t.Fatalf("the star did not open the editor on the server folder alone: %+v", w.view.bookmark)
	}
	w.click(hitSFTPBookmarkSave)
	if !w.directoryFavorite(false) {
		t.Fatal("favorite not added")
	}
	w.navigate(false, "/home/test/docs")
	dualWait(t, state, w, view, func() bool { return !w.view.busy && w.view.path == "/home/test/docs" })
	w.click(hitSFTPBookmarkList)
	view.Driver().Pump()
	view.Rest()
	mark := dualHitLabel(t, view, "/home/test")
	view.Click(mark.X+10, mark.Y+10)
	dualWait(t, state, w, view, func() bool { return !w.view.busy && w.view.path == "/home/test" })
}

func TestSFTPWindowArchivesUseBoundConnectionViewAndNotices(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	remote.mu.Lock()
	remote.entries[w.view.path] = append(remote.entries[w.view.path], workbenchFileInfo{name: "pack.zip", size: 10, mode: 0644})
	remote.files["/home/test/pack.zip"] = []byte("archive")
	remote.mu.Unlock()
	w.refresh(false)
	dualWait(t, state, w, view, func() bool { return !w.view.busy && len(w.view.rows) == 3 })
	var command string
	conn := w.session.conn.(*fakeConn)
	conn.mu.Lock()
	conn.runCommand = func(_ context.Context, value string, _ int) ([]byte, error) { command = value; return nil, nil }
	conn.mu.Unlock()
	state.activeSessionID = 0
	for i := range w.view.rows {
		if w.view.rows[i].entry.Name == "pack.zip" {
			w.view.sftpFolder.selectRow(i, 0)
		}
	}
	w.fileAction(false, hitSFTPExtract)
	if w.view.dialog != sftpDialogExtract {
		t.Fatal("extract action followed the active tab")
	}
	w.click(hitSFTPDialogSubmit)
	dualWait(t, state, w, view, func() bool { return !w.view.extracting && !w.view.busy })
	if !strings.Contains(command, "'/home/test/pack.zip'") {
		t.Fatal("wrong extraction target", command)
	}

	longDirectory := "/home/test/" + strings.Repeat("very-long-directory/", 20)
	w.view.path = longDirectory
	for i := range w.view.rows {
		w.view.rows[i].selected = w.view.rows[i].entry.Name == "docs"
	}
	w.selectionChanged(false)
	w.activeLocal, w.view.local = false, false
	conn.mu.Lock()
	conn.runCommand = func(_ context.Context, value string, _ int) ([]byte, error) {
		command = value
		return []byte(archiveMissingTool + "gzip\n"), fmt.Errorf("exit 127")
	}
	conn.mu.Unlock()
	w.window.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	view.Rest()
	compress := sftpWindowActions[1].At(sftpWindowActionIndex(hitSFTPCompress))
	button := dualHit(t, view, compress)
	if err := view.Click(button.X+button.Width/2, button.Y+button.Height/2); err != nil {
		t.Fatal(err)
	}
	if w.view.dialog != sftpDialogCompress {
		t.Fatal("compress action followed the active tab")
	}
	w.click(hitSFTPDialogSubmit)
	dualWait(t, state, w, view, func() bool { return !w.view.extracting && !w.view.busy && len(w.notices.items) == 1 })
	if !strings.Contains(command, longDirectory+"docs") {
		t.Fatal("wrong compression target", command)
	}
	detail := w.notices.items[0].detail
	if len(state.fileNotices.items) != 0 || !strings.Contains(detail, "gzip") || !strings.Contains(detail, "docs") || !strings.Contains(detail, "…") {
		t.Fatalf("archive failure escaped its origin window: main=%+v detached=%q", state.fileNotices.items, detail)
	}
}

func TestSFTPWindowLocalSelectionOffersAndRunsCompression(t *testing.T) {
	_, w, _, host, root := dualSFTPFixture(t, 1)
	driver := host.windows[0].view
	folder := w.folder(true)
	folder.selectRow(sftpRowNameIndex(folder.rows, "中文上传.yml"), 0)
	w.selectionChanged(true)
	found := false
	for _, action := range w.selectionActions(true) {
		if action.index == sftpWindowActionIndex(hitSFTPCompress) {
			found = true
		}
	}
	if !found {
		t.Fatal("the local transfer pane offers no compression")
	}
	w.fileAction(true, hitSFTPCompress)
	if w.view.dialog != sftpDialogCompress {
		t.Fatal("the local compression action did not open its dialog")
	}
	w.view.dialogEditor = text.Editor{}
	w.view.dialogEditor.Insert("picked.zip")
	w.click(hitSFTPDialogSubmit)
	dualWait(t, w.owner, w, driver, func() bool { return !w.view.extracting && !w.view.localBusy })
	names := readLocalArchiveNames(t, filepath.Join(root, "picked.zip"))
	if !slices.Contains(names, "中文上传.yml") || sftpRowNameIndex(folder.rows, "picked.zip") < 0 {
		t.Fatal("local compression did not pack and refresh the selection")
	}
	folder.rows = []sftpRow{{entry: sftpclient.Entry{Name: "link", Mode: os.ModeSymlink}, selected: true}}
	w.selectionChanged(true)
	for _, action := range w.selectionActions(true) {
		if action.index == sftpWindowActionIndex(hitSFTPCompress) {
			t.Fatal("the local transfer pane offers to compress a symbolic link")
		}
	}
}

func TestSFTPWindowExtractIntoCurrentDirectory(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1.25)
	view := host.windows[0].view
	remote.mu.Lock()
	remote.entries[w.view.path] = append(remote.entries[w.view.path], workbenchFileInfo{name: "pack.zip", size: 10, mode: 0o644})
	remote.files["/home/test/pack.zip"] = []byte("archive")
	remote.mu.Unlock()
	w.refresh(false)
	dualWait(t, state, w, view, func() bool { return !w.view.busy && len(w.view.rows) == 3 })

	var command string
	conn := w.session.conn.(*fakeConn)
	conn.mu.Lock()
	conn.runCommand = func(_ context.Context, value string, _ int) ([]byte, error) {
		command = value
		return nil, nil
	}
	conn.mu.Unlock()

	for i := range w.view.rows {
		if w.view.rows[i].entry.Name == "pack.zip" {
			w.view.sftpFolder.selectRow(i, 0)
		}
	}
	w.fileAction(false, hitSFTPExtract)
	if w.view.dialog != sftpDialogExtract || w.view.extractIntoCurrent {
		t.Fatalf("dialog=%d direct=%t", w.view.dialog, w.view.extractIntoCurrent)
	}
	w.window.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	dualClickID(t, view, hitSFTPExtractDirect)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !w.view.extractIntoCurrent {
		t.Fatal("direct extract checkbox did not toggle in detached SFTP window")
	}
	if w.textInput(app.TextInputContext{ID: hitSFTPDialogField}) != nil {
		t.Fatal("disabled folder field still exposed a TextInput in detached SFTP window")
	}
	field, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPDialogField)
	if !ok || !field.Disabled {
		t.Fatalf("folder field not disabled in detached SFTP window: %+v ok=%t", field, ok)
	}
	direct, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPExtractDirect)
	if !ok || !direct.Checked {
		t.Fatalf("direct extract checkbox not checked in detached SFTP window: %+v ok=%t", direct, ok)
	}

	if res := w.key(gfx.KeyEvent{Target: hitSFTPExtractDirect, Key: gfx.KeyEnter}); !res.Handled {
		t.Fatal("Enter on direct extract checkbox did not submit in detached SFTP window")
	}
	dualWait(t, state, w, view, func() bool { return !w.view.extracting && !w.view.busy })
	if !strings.Contains(command, "cd -- '/home/test'") || !strings.Contains(command, "unzip -q -n -- '/home/test/pack.zip'") || strings.Contains(command, "mkdir --") {
		t.Fatalf("detached direct extract command = %q", command)
	}
}

func TestSFTPWindowExternalEditorConflictAndCloseStayInOrigin(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1.25)
	view := host.windows[0].view
	state.options.OpenPath = func(string) error { return nil }
	state.options.EditQuietPeriod = 5 * time.Millisecond
	state.activeSessionID = 0
	for i := range w.view.rows {
		if w.view.rows[i].entry.Name == "notes.txt" {
			w.view.sftpFolder.selectRow(i, 0)
		}
	}
	w.fileAction(false, hitSFTPEditExternal)
	dualWait(t, state, w, view, func() bool { return len(state.edits.list) == 1 })
	edit := &state.edits.list[0]
	if edit.origin != w {
		t.Fatal("external edit lost origin")
	}
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte("changed on server")
	remote.mu.Unlock()
	if err := os.WriteFile(edit.local, []byte("my edited content"), 0600); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return edit.conflicted && w.externalConflict != 0 })
	view.Driver().Pump()
	view.Rest()
	if w.externalConflict == 0 || state.modal != modalNone {
		t.Fatal("conflict appeared outside its native window")
	}
	next := "/home/test/docs/guide.md"
	state.openNextExternalEdit(&w.session, w.view, []string{next})
	w.click(hitSFTPWindowExternalReplace)
	if w.externalConflict != edit.id || len(w.notices.items) == 0 || w.notices.items[len(w.notices.items)-1].detail == "" {
		t.Fatal("a busy reader dismissed the detached conflict or gave no feedback")
	}
	dualWait(t, state, w, view, func() bool { return state.editForRemote(w.session.ID, next) != nil })
	button := dualHit(t, view, hitSFTPWindowExternalReplace)
	view.Click(button.X+10, button.Y+10)
	dualWait(t, state, w, view, func() bool { return remoteText(remote, "/home/test/notes.txt") == "my edited content" && !edit.saving })
	local := edit.local
	w.window.RequestClose()
	if !w.closeConfirm {
		t.Fatal("external sync stopped without close confirmation")
	}
	w.click(hitSFTPWindowCloseCancel)
	if w.closed {
		t.Fatal("cancel closed editor sync")
	}
	w.window.RequestClose()
	w.click(hitSFTPWindowCloseConfirm)
	if _, err := os.Stat(local); !os.IsNotExist(err) || len(state.edits.list) != 0 {
		t.Fatal("external edit not released", err)
	}
}

func BenchmarkSFTPWindowScroll(b *testing.B) {
	for _, count := range []int{1000, 20000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			state, session, _, _ := openTestSFTP(b)
			w := &sftpWindow{owner: state, session: *session, view: session.files}
			w.ui.split = ui.SplitterState{Ratio: .5}
			entries := make([]sftpclient.Entry, count)
			for i := range entries {
				entries[i] = sftpclient.Entry{Name: fmt.Sprintf("配置文件-%05d.yml", i), Size: 123, ModTime: time.Unix(100, 0)}
			}
			w.view.rows = prepareSFTPRows(nil, entries)
			w.view.lfolder.rows = prepareSFTPRows(nil, entries)
			w.view.lfolder.path = filepath.Clean(os.TempDir())
			var canvas gfx.Canvas
			w.paint(&canvas, gfx.Size{Width: 1200, Height: 800})
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				w.ui.offset[0] = float32(i%64) * sftpRowHeight
				w.wake()
				canvas.Reset()
				w.paint(&canvas, gfx.Size{Width: 1200, Height: 800})
			}
		})
	}
}

func TestSFTPWindowDropOverlayKeepsTargetsAndShowsDirection(t *testing.T) {
	for _, scale := range []float64{1, 1.25, 1.5, 1.75, 2} {
		for _, light := range []bool{false, true} {
			t.Run(fmt.Sprintf("%.2f-light-%t", scale, light), func(t *testing.T) {
				state, w, _, host, _ := dualSFTPFixture(t, scale)
				view := host.windows[0].view
				if light {
					state.setAppearance(appearanceLight)
					w.window.Invalidate()
					view.Driver().Pump()
				}
				before := len(view.Snapshot().Hits)
				list := w.ui.list[1]
				accepted, err := view.Drop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: list.X + 30, Y: list.Y + list.Height - 20})
				if err != nil || !accepted {
					t.Fatal("system upload hover refused", err)
				}
				if len(view.Snapshot().Hits) != before {
					t.Fatal("overlay changed file hit regions")
				}
				contains := func(label string) bool {
					for _, text := range view.Snapshot().Texts {
						if text.Value == label {
							return true
						}
					}
					return false
				}
				if !contains(state.messages.SFTPWindow.DropUploadHint) || !contains(w.view.path) {
					t.Fatal("upload overlay lost direction or target")
				}
				if dir := os.Getenv("MOTTY_SFTP_WINDOW_SCREENSHOT_DIR"); dir != "" {
					os.MkdirAll(dir, 0700)
					view.Screenshot(filepath.Join(dir, fmt.Sprintf("overlay-%.2f-light-%t.png", scale, light)))
				}
				view.Drop(gfx.FileDropEvent{Phase: gfx.FileDropLeave})
				if w.drag.active {
					t.Fatal("leaving did not clear overlay")
				}
				list = w.ui.list[0]
				w.drag = sftpWindowDrag{active: true, at: gfx.Point{X: list.X + 30, Y: list.Y + list.Height - 20}}
				w.window.Invalidate()
				view.Driver().Pump()
				if !contains(state.messages.SFTPWindow.DropDownloadHint) {
					t.Fatal("download overlay has wrong direction")
				}
				view.Keys("escape")
				if w.drag.active || len(w.view.transfers) != 0 {
					t.Fatal("cancelled hover queued a transfer")
				}
			})
		}
	}
}

func TestSFTPWindowGlobalHistoryRemovalRepaintsNativeQueue(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	w.queueEntries(true, []sftpclient.Entry{{Name: "中文上传.yml"}}, dir, w.view.path)
	dualWait(t, state, w, view, func() bool { return len(w.view.transfers) == 1 && !sftpTransfersActive(w.view.transfers) })
	if w.ui.queueBounds.Width == 0 {
		t.Fatal("queue not visible")
	}
	index := state.transfers.byTask[transferKey{w.view, w.view.transfers[0].ID}]
	state.removeTransfer(index)
	view.Driver().Pump()
	if w.queueCount() != 0 || w.ui.queueBounds.Width != 0 {
		t.Fatal("global removal left a stale native queue")
	}
}

func TestSFTPWindowMovesSelectionThroughContextMenu(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{
		{name: "file and folder"},
		{name: "partial failure", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, w, remote, host, _ := dualSFTPFixture(t, 1)
			preview := host.windows[0].view
			const target = "/home/test/target"
			if err := remote.Mkdir(target); err != nil {
				t.Fatal(err)
			}
			if tc.fail {
				remote.mu.Lock()
				remote.renameErrAt = map[string]error{"/home/test/docs": os.ErrPermission}
				remote.mu.Unlock()
			}
			w.refresh(false)
			dualWait(t, state, w, preview, func() bool { return !w.view.busy && len(w.view.rows) == 3 })
			w.view.sftpFolder.selectRow(sftpRowIndex(t, w.view, "docs"), 0)
			w.view.sftpFolder.selectRow(sftpRowIndex(t, w.view, "notes.txt"), keymap.Primary)
			w.selectionChanged(false)
			w.invalidate()
			if err := preview.RightClickLabel("notes.txt"); err != nil {
				t.Fatal(err)
			}
			dualClickMenuLabel(t, preview, w.windowMenuRowLabel(sftpWindowMenuActions.At(sftpWindowActionIndex(hitSFTPMove))))
			if w.view.dialog != sftpDialogMove || len(w.view.dialogEntries) != 2 {
				t.Fatal("Move to did not capture both selected entries")
			}

			app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&w.view.dialogEditor)
			w.view.dialogEditor.Insert("docs")
			w.click(hitSFTPDialogSubmit)
			if w.view.dialog != sftpDialogMove || w.view.dialogError != state.messages.SFTPErrMoveInside {
				t.Fatal("Move to allowed the selected folder as the destination")
			}
			app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&w.view.dialogEditor)
			w.view.dialogEditor.Insert("target")
			w.click(hitSFTPDialogSubmit)
			dualWait(t, state, w, preview, func() bool {
				return !w.view.busy && sftpRowIndexOrNegative(w.view, "notes.txt") < 0
			})

			if got := remoteText(remote, target+"/notes.txt"); got != "hello world" {
				t.Fatalf("moved file has content %q", got)
			}
			if remains := sftpRowIndexOrNegative(w.view, "docs") >= 0; remains != tc.fail {
				t.Fatalf("source listing contains docs: %v, want %v", remains, tc.fail)
			}
			if tc.fail {
				if len(w.notices.items) != 1 || !strings.Contains(w.notices.items[0].detail, "/home/test/docs") {
					t.Fatalf("notice did not identify the failed folder: %+v", w.notices.items)
				}
			} else if entry, err := remote.Stat(target + "/docs"); err != nil || !entry.IsDir() {
				t.Fatalf("selected folder was not moved: %v, %v", entry, err)
			}
		})
	}
}

func TestSFTPWindowEditSelectionOpensEachRemoteFile(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1)
	state.options.OpenPath = func(string) error { return nil }
	remote.mu.Lock()
	remote.files["/home/test/table.bin"] = []byte{0, 0xff, 1}
	remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: "table.bin", size: 3, mode: 0600})
	remote.mu.Unlock()
	folder := w.folder(false)
	state.listSFTP(w.view, "/home/test")
	dualWait(t, state, w, host.windows[0].view, func() bool { return !w.view.busy && len(folder.rows) == 3 })
	for i := range folder.rows {
		folder.rows[i].selected = true
	}
	canEdit := func() bool {
		w.selectionChanged(false)
		for _, action := range w.selectionActions(false) {
			if sftpWindowActionIDs[action.index] == hitSFTPEditExternal {
				return true
			}
		}
		return false
	}
	if canEdit() {
		t.Fatal("selection containing a directory offered Edit")
	}
	for i := range folder.rows {
		folder.rows[i].selected = !folder.rows[i].entry.IsDir()
	}
	if !canEdit() {
		t.Fatal("Edit is missing for the selected remote files")
	}
	w.fileAction(false, hitSFTPEditExternal)
	dualWait(t, state, w, host.windows[0].view, func() bool { return len(state.edits.list) == 2 })
	for _, name := range []string{"notes.txt", "table.bin"} {
		edit := state.editForRemote(w.session.ID, "/home/test/"+name)
		if edit == nil || edit.origin != w || edit.binary != (name == "table.bin") {
			t.Fatalf("wrong edit for %s: %+v", name, edit)
		}
	}
}

func TestSFTPWindowExternalEditorSendsEverySaveBack(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1.0)
	state.options.EditQuietPeriod = 10 * time.Millisecond
	state.options.OpenPath = func(string) error { return nil }

	remoteRows := w.folder(false).rows
	found := false
	for i := range remoteRows {
		if remoteRows[i].entry.Name == "notes.txt" {
			remoteRows[i].selected = true
			found = true
		} else {
			remoteRows[i].selected = false
		}
	}
	if !found {
		t.Fatalf("notes.txt not found in remote rows")
	}
	w.fileAction(false, hitSFTPEditExternal)

	dualWait(t, state, w, host.windows[0].view, func() bool {
		return len(state.edits.list) == 1
	})

	edit := &state.edits.list[0]
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(edit.local, []byte("window save content\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dualWait(t, state, w, host.windows[0].view, func() bool {
		return remoteText(remote, "/home/test/notes.txt") == "window save content\n" && !state.edits.list[0].saving
	})
}

// The system's "one screen at a time" wheel setting moves the file list by a
// page of the rows it shows, keeping the last of them in view. The window is
// taller than the list, so a notch that moved the window's screen would skip
// files without ever showing them.
func TestSFTPWindowWheelPageMovesOneScreenOfRows(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1.5)
	entries := make([]sftpclient.Entry, 1000)
	for i := range entries {
		entries[i].Name = fmt.Sprintf("file-%04d.yml", i)
	}
	w.view.lfolder.rows = prepareSFTPRows(nil, entries)
	w.window.Invalidate()
	host.windows[0].view.Driver().Pump()
	list := w.ui.list[0]
	visible := w.folder(true).visibleRows
	if visible < 3 || len(entries) < visible*3 {
		t.Fatalf("visible rows %d of %d files cannot show a page and more", visible, len(entries))
	}
	window := gfx.Size{Width: 1400, Height: 900}
	w.scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: float32(window.Height), Pages: 1, Viewport: window})
	if got := w.folder(true).first; got >= visible || got < visible/2 {
		t.Fatalf("one page notch moved the list to row %d, want most of a screen of %d with an overlap", got, visible)
	}
	if int(window.Height)/int(sftpRowHeight) <= visible {
		t.Fatalf("the window's screen (%d rows) is not taller than the list's (%d), so the page cannot tell them apart", int(window.Height)/int(sftpRowHeight), visible)
	}
	w.scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: -float32(window.Height), Pages: -1, Viewport: window})
	if got := w.folder(true).first; got != 0 {
		t.Fatalf("a page notch up left the list at row %d, want the top", got)
	}
}
