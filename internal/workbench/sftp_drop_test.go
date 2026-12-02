package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func dropFixture(t *testing.T) (*State, *Session, *workbenchSFTPRemote, gfx.Rect, []string) {
	t.Helper()
	state, session, _, remote := openTestSFTP(t)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	panel := state.contextRect
	if panel.Width == 0 {
		t.Fatal("the paint reported no files panel")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "dropped.txt")
	folder := filepath.Join(dir, "tree")
	os.WriteFile(file, []byte("dropped"), 0o644)
	os.Mkdir(folder, 0o755)
	os.WriteFile(filepath.Join(folder, "leaf.txt"), []byte("leaf"), 0o644)
	return state, session, remote, panel, []string{file, folder}
}

func waitTransfersDone(t *testing.T, state *State, session *Session, count int) {
	t.Helper()
	waitSFTP(t, state, session, func(view *sftpView) bool {
		if len(view.transfers) != count {
			return false
		}
		for _, transfer := range view.transfers {
			if transfer.State != sftpclient.TransferCompleted {
				return false
			}
		}
		return true
	})
}

func TestDroppedFilesUploadIntoTheFolderShown(t *testing.T) {
	state, session, remote, panel, paths := dropFixture(t)
	missing := filepath.Join(filepath.Dir(paths[0]), "missing.txt")
	paths = append([]string{missing}, paths...)
	at := gfx.FileDropEvent{X: panel.X + panel.Width/2, Y: panel.Y + panel.Height - 40, Paths: paths}
	at.Phase = gfx.FileDropOver
	if result := state.FileDrop(at); !result.Handled || !session.files.dropping {
		t.Fatalf("hover result %+v, dropping %v", result, session.files.dropping)
	}
	at.Phase = gfx.FileDropDrop
	if result := state.FileDrop(at); !result.Handled {
		t.Fatalf("drop result %+v", result)
	}
	if session.files.dropping {
		t.Fatal("the drop target highlight stayed after the drop")
	}
	wantStatus := fmt.Sprintf(state.messages.Tools.DropUploadingFmt, 2, session.files.path)
	if session.files.status != wantStatus || !strings.Contains(session.files.errorText, "missing.txt") {
		t.Fatalf("drop status = %q, error = %q", session.files.status, session.files.errorText)
	}
	waitTransfersDone(t, state, session, 2)
	remote.mu.Lock()
	file, leaf := string(remote.files["/home/test/dropped.txt"]), string(remote.files["/home/test/tree/leaf.txt"])
	remote.mu.Unlock()
	if file != "dropped" || leaf != "leaf" {
		t.Fatalf("remote has file %q, leaf %q", file, leaf)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return !v.busy && sftpRowIndexOrNegative(v, "dropped.txt") >= 0 && sftpRowIndexOrNegative(v, "tree") >= 0
	})
}

func TestDroppedMixedBatchUploadsEveryItem(t *testing.T) {
	const count = 40
	source := t.TempDir()
	var paths, files []string
	for index := range count {
		name := fmt.Sprintf("item-%02d", index)
		local := filepath.Join(source, name)
		paths = append(paths, local)
		if index%2 == 0 {
			if err := os.MkdirAll(filepath.Join(local, "nested"), 0o755); err != nil {
				t.Fatal(err)
			}
			name += "/nested/leaf.txt"
		}
		if err := os.WriteFile(filepath.Join(source, filepath.FromSlash(name)), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, name)
	}
	for _, protocol := range []string{"SFTP", "SCP"} {
		t.Run(protocol, func(t *testing.T) {
			var state *State
			var session *Session
			var mu *sync.Mutex
			var read func(string) string
			if protocol == "SFTP" {
				var remote *workbenchSFTPRemote
				state, session, _, remote = openTestSFTP(t)
				mu = &remote.mu
				read = func(name string) string { return string(remote.files[name]) }
			} else {
				var remote *scpServer
				state, session, _, remote = openScpFallback(t, transferSCP, nil)
				waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 1 })
				mu = &remote.mu
				read = func(name string) string { return remote.files[name] }
			}
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
			panel := state.contextRect
			// Hold back the server so early uploads cannot free queue slots.
			mu.Lock()
			at := gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: panel.X + panel.Width/2, Y: panel.Y + panel.Height - 40, Paths: paths}
			result := state.FileDrop(at)
			mu.Unlock()
			if !result.Handled || len(session.files.transfers) != count {
				t.Fatalf("drop handled=%t, queued %d of %d, status = %q", result.Handled, len(session.files.transfers), count, session.files.status)
			}
			waitTransfersDone(t, state, session, count)
			mu.Lock()
			defer mu.Unlock()
			for _, name := range files {
				if got := read("/home/test/" + name); got != name {
					t.Errorf("remote %s = %q, want %q", name, got, name)
				}
			}
		})
	}
}

func TestDroppedFilesOnAFolderRowGoIntoThatFolder(t *testing.T) {
	state, session, remote, panel, paths := dropFixture(t)
	row := -1
	for index, candidate := range session.files.rows {
		if candidate.entry.Name == "docs" {
			row = index
		}
	}
	if row < 0 {
		t.Fatal("no docs row")
	}
	event := gfx.FileDropEvent{
		X: panel.X + 40, Y: panel.Y + 60, Paths: paths[:1],
		Target: contextID(hitSFTPEntryList.At(row - session.files.first)),
	}
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	if session.files.dropRow != row {
		t.Fatalf("hover row %d, want %d", session.files.dropRow, row)
	}
	event.Phase = gfx.FileDropDrop
	state.FileDrop(event)
	waitTransfersDone(t, state, session, 1)
	remote.mu.Lock()
	_, there := remote.files["/home/test/docs/dropped.txt"]
	remote.mu.Unlock()
	if !there {
		t.Fatal("the file did not arrive in docs")
	}
}

func TestDropIsRefusedOutsideThePanelAndLeaveClearsTheHighlight(t *testing.T) {
	state, session, _, panel, paths := dropFixture(t)
	// The window bar takes a file the drop could play back as a recording, so
	// what a drop outside the panel must not do is aim the panel at it or start
	// an upload.
	outside := gfx.FileDropEvent{X: panel.X - 50, Y: 4, Paths: paths}
	outside.Phase = gfx.FileDropOver
	state.FileDrop(outside)
	if session.files.dropping {
		t.Fatal("the window bar showed the panel's drop target")
	}
	outside.Phase = gfx.FileDropDrop
	state.FileDrop(outside)
	if len(session.files.transfers) != 0 {
		t.Fatalf("a drop outside the panel started %d transfers", len(session.files.transfers))
	}

	over := gfx.FileDropEvent{X: panel.X + 40, Y: panel.Y + 60}
	over.Phase = gfx.FileDropOver
	state.FileDrop(over)
	if !session.files.dropping {
		t.Fatal("hover over the panel did not show the target")
	}
	state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropLeave})
	if session.files.dropping {
		t.Fatal("leaving did not clear the target")
	}
}

func TestDropOnTheLocalPaneIsRefused(t *testing.T) {
	state, session, _, panel, paths := dropFixture(t)
	state.Click(hitSFTPPaneToggle)
	event := gfx.FileDropEvent{X: panel.X + 40, Y: panel.Y + 60, Paths: paths}
	event.Phase = gfx.FileDropDrop
	if result := state.FileDrop(event); result.Handled || len(session.files.transfers) != 0 {
		t.Fatalf("the local pane took a drop: %+v", result)
	}
}

func terminalPoint(panel gfx.Rect) (float32, float32) {
	if panel.X > 100 {
		return panel.X - 50, panel.Y + 60
	}
	return panel.X + panel.Width + 200, panel.Y + 60
}

func TestDroppedFilesOnTheTerminalUploadIntoTheShellsFolder(t *testing.T) {
	state, session, remote, panel, paths := dropFixture(t)
	session.term.screen.Write([]byte("\x1b]7;file:///home/test/docs\x07"))
	x, y := terminalPoint(panel)
	event := gfx.FileDropEvent{X: x, Y: y, Paths: paths[:1]}
	event.Phase = gfx.FileDropOver
	if result := state.FileDrop(event); !result.Handled || state.terminalDrop.directory != "/home/test/docs" {
		t.Fatalf("hover result %+v, target %+v", result, state.terminalDrop)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	event.Phase = gfx.FileDropDrop
	if result := state.FileDrop(event); !result.Handled {
		t.Fatalf("drop result %+v", result)
	}
	if state.terminalDrop.session != 0 {
		t.Fatal("the terminal's drop target stayed after the drop")
	}
	if state.transfers.open {
		t.Fatal("the transfer center opened over the terminal")
	}
	waitTransfersDone(t, state, session, 1)
	remote.mu.Lock()
	got := string(remote.files["/home/test/docs/dropped.txt"])
	remote.mu.Unlock()
	if got != "dropped" {
		t.Fatalf("the shell's folder holds %q", got)
	}
	want := fmt.Sprintf(state.messages.Tools.DropTerminalDoneFmt, 1, "/home/test/docs")
	if last := state.fileNotices.items[len(state.fileNotices.items)-1]; last.detail != want || last.kind != components.ToastSuccess {
		t.Fatalf("notices %+v, want a success saying %q", state.fileNotices.items, want)
	}
	if len(state.terminalUploads) != 0 {
		t.Fatal("a finished drop is still followed")
	}
}

func TestDroppedFilesWithConflictsAskBeforeReportingAnOutcome(t *testing.T) {
	state, session, _, panel, paths := dropFixture(t)
	x, y := terminalPoint(panel)
	event := gfx.FileDropEvent{X: x, Y: y, Paths: paths[:1]}
	event.Phase = gfx.FileDropDrop
	state.FileDrop(event)
	waitTransfersDone(t, state, session, 1)
	notices := len(state.fileNotices.items)
	state.FileDrop(event) // the same name is already there
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.conflictPrompt.targets) == 1 })
	if len(state.terminalUploads) != 1 || len(state.fileNotices.items) != notices {
		t.Fatal("an upload awaiting the overwrite choice was reported as a failure")
	}
	state.Click(hitTransferConflictReplace)
	waitSFTP(t, state, session, func(*sftpView) bool { return len(state.terminalUploads) == 0 })
	last := state.fileNotices.items[len(state.fileNotices.items)-1]
	if last.kind != components.ToastSuccess || !strings.Contains(last.detail, "/home/test") {
		t.Fatalf("notices %+v, want success after confirming the overwrite", state.fileNotices.items)
	}
}

func TestDroppedFilesOnATerminalWithoutAReportGoToThePanelsFolder(t *testing.T) {
	state, session, remote, panel, paths := dropFixture(t)
	x, y := terminalPoint(panel)
	event := gfx.FileDropEvent{X: x, Y: y, Paths: paths[:1]}
	event.Phase = gfx.FileDropDrop
	if result := state.FileDrop(event); !result.Handled {
		t.Fatalf("drop result %+v", result)
	}
	waitTransfersDone(t, state, session, 1)
	remote.mu.Lock()
	_, there := remote.files["/home/test/dropped.txt"]
	remote.mu.Unlock()
	if !there {
		t.Fatal("the file did not arrive in the folder the panel shows")
	}
}

func TestDropOnATerminalWhoseFolderIsUnknownIsRefused(t *testing.T) {
	state, session, _, panel, paths := dropFixture(t)
	state.closeSFTP(session)
	x, y := terminalPoint(panel)
	event := gfx.FileDropEvent{X: x, Y: y, Paths: paths[:1]}
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	// The window takes a file that could be a recording anywhere, so what the
	// terminal without a folder must not do is offer itself as the upload target.
	if state.terminalDrop != (terminalDrop{}) {
		t.Fatalf("a terminal with no known folder took the hover: %+v", state.terminalDrop)
	}
}

func TestDroppedFilesOnTheTerminalRefreshesSFTPViews(t *testing.T) {
	state, session, w, remote, _ := openSFTPTabFixture(t)
	w.navigate(false, "/home/test/docs")
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && w.view.path == "/home/test/docs" })

	dir := t.TempDir()
	externalFile := filepath.Join(dir, "terminal_upload.txt")
	if err := os.WriteFile(externalFile, []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	upload := terminalDrop{session: session.ID, directory: "/home/test/docs"}
	if !state.uploadToTerminalFolder(upload, []string{externalFile}) {
		t.Fatal("uploadToTerminalFolder failed")
	}

	waitSFTP(t, state, session, func(*sftpView) bool {
		return len(state.terminalUploads) == 0 &&
			len(session.files.transfers) > 0 &&
			!sftpTransfersActive(session.files.transfers)
	})

	waitSFTPTab(t, state, w, func() bool {
		return !w.view.busy && sftpRowIndexOrNegative(w.view, "terminal_upload.txt") >= 0
	})
	_ = remote
}

func TestDroppedFilesOnSubfolderRowRefreshesOpenView(t *testing.T) {
	state, session, w, remote, _ := openSFTPTabFixture(t)
	w.navigate(false, "/home/test")
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && w.view.path == "/home/test" })

	session.files.path = "/home/test/docs"
	state.listSFTP(session.files, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })

	docsRow := -1
	for idx, r := range w.folder(false).rows {
		if r.entry.Name == "docs" {
			docsRow = idx
			break
		}
	}
	if docsRow < 0 {
		t.Fatal("docs row not found in w")
	}

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1500, Height: 900})

	remoteRect := w.ui.list[1]
	dropX := remoteRect.X + 24
	dropY := remoteRect.Y + float32(docsRow)*sftpRowHeight + sftpRowHeight/2

	dir := t.TempDir()
	externalFile := filepath.Join(dir, "dropped_on_docs.txt")
	if err := os.WriteFile(externalFile, []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	at := gfx.FileDropEvent{
		Phase: gfx.FileDropDrop,
		X:     dropX,
		Y:     dropY,
		Paths: []string{externalFile},
	}
	if result := state.FileDrop(at); !result.Handled {
		t.Fatal("FileDrop not handled")
	}

	waitSFTPTab(t, state, w, func() bool {
		return !w.view.busy &&
			!w.view.refreshAfterTransfers &&
			!sftpTransfersActive(w.view.worker.Transfers(nil))
	})

	waitSFTP(t, state, session, func(v *sftpView) bool {
		return !v.busy && sftpRowIndexOrNegative(v, "dropped_on_docs.txt") >= 0
	})
	_ = remote
}

func TestDroppedDirectoryRefreshesFolder(t *testing.T) {
	state, session, w, remote, _ := openSFTPTabFixture(t)
	w.navigate(false, "/home/test")
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && w.view.path == "/home/test" })

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1500, Height: 900})

	remoteRect := w.ui.list[1]
	dropX := remoteRect.X + 24
	dropY := remoteRect.Y + remoteRect.Height - 12

	localDir := t.TempDir()
	folderToUpload := filepath.Join(localDir, "new_folder")
	if err := os.Mkdir(folderToUpload, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folderToUpload, "inner.txt"), []byte("inner"), 0644); err != nil {
		t.Fatal(err)
	}

	at := gfx.FileDropEvent{
		Phase: gfx.FileDropDrop,
		X:     dropX,
		Y:     dropY,
		Paths: []string{folderToUpload},
	}
	if result := state.FileDrop(at); !result.Handled {
		t.Fatal("FileDrop not handled")
	}

	waitSFTPTab(t, state, w, func() bool {
		return !w.view.busy &&
			!w.view.refreshAfterTransfers &&
			!sftpTransfersActive(w.view.worker.Transfers(nil))
	})

	waitSFTPTab(t, state, w, func() bool {
		return sftpRowIndexOrNegative(w.view, "new_folder") >= 0
	})
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return sftpRowIndexOrNegative(v, "new_folder") >= 0
	})
	_ = remote
}
