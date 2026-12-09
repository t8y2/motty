package workbench

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

func TestCompressionKeepsPendingDirectoryNavigation(t *testing.T) {
	state, session, connection, remote := openTestSFTP(t)
	view := session.files
	view.worker.Close()
	<-view.worker.Done()
	gate := &historyGateRemote{workbenchSFTPRemote: remote, started: make(chan int, 1), gates: []chan struct{}{make(chan struct{})}}
	view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return gate, nil }, nil)
	archiveDone := make(chan struct{})
	defer close(gate.gates[0])
	connection.mu.Lock()
	connection.runCommand = func(ctx context.Context, _ string, _ int) ([]byte, error) {
		select {
		case <-archiveDone:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	connection.mu.Unlock()
	state.startSFTPArchive(session, view, view.path, []string{"notes.txt"}, "notes.zip", "pack", true)
	state.pumpSFTP(session)
	if !state.sftpNavigationReady(view, false) {
		t.Fatal("the file panel cannot navigate while compression runs")
	}
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitSFTPCompressionCancel); !ok {
		t.Fatal("compression has no separate cancel button in the files panel")
	}
	state.navigateSFTPDirectory(view, "/home/test/docs")
	select {
	case <-gate.started:
	case <-time.After(4 * time.Second):
		t.Fatal("navigation did not start while compression was running")
	}
	nav, status := view.navigation, view.status
	close(archiveDone)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.extracting })
	if !view.busy || view.navigation != nav || view.status != status {
		t.Fatalf("compression completion interrupted navigation: busy=%v path=%q status=%q", view.busy, view.navigation.path, view.status)
	}
}

func TestSFTPWindowCancelsCompressionAfterBrowsing(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	preview := host.windows[0].view
	connection := w.session.conn.(*fakeConn)
	connection.mu.Lock()
	connection.runCommand = func(ctx context.Context, _ string, _ int) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	connection.mu.Unlock()
	state.startSFTPArchive(&w.session, w.view, w.view.path, []string{"docs"}, "docs.zip", "zip", true)
	defer func() {
		if w.view.cancelExtract != nil {
			w.view.cancelExtract()
		}
	}()
	w.navigate(false, "/home/test/docs")
	dualWait(t, state, w, preview, func() bool { return !w.view.busy && w.view.path == "/home/test/docs" })
	button := dualHit(t, preview, hitSFTPCompressionCancel)
	if err := preview.Click(button.X+button.Width/2, button.Y+button.Height/2); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, preview, func() bool { return !w.view.extracting })
	if w.view.busy || w.view.path != "/home/test/docs" || len(w.notices.items) != 1 || w.notices.items[0].kind != components.ToastInfo {
		t.Fatalf("canceling compression disturbed the folder or lost its notice: path=%q notices=%+v", w.view.path, w.notices.items)
	}
}

func TestRemoteFolderContextMenuCompressesOnTheServerAndRefreshes(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "docs")
	state.sftpMenu = sftpMenu{open: true, session: session.ID, at: gfx.Point{X: 80, Y: 140}}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := menuHit(&canvas, state, hitSFTPMenuCompress); !ok {
		t.Fatal("remote folder has no Compress menu item")
	}
	chooseMenu(t, state, hitSFTPMenuCompress)
	if view.dialog != sftpDialogCompress || view.dialogEditor.String() != "docs.tar.gz" {
		t.Fatalf("compression dialog = %v, name = %q", view.dialog, view.dialogEditor.String())
	}
	var dialogCanvas gfx.Canvas
	state.Paint(&dialogCanvas, gfx.Size{Width: 1400, Height: 900})
	fieldID := hitSFTPDialogField
	if _, ok := hitByID(&dialogCanvas, fieldID); !ok {
		t.Fatal("compression dialog did not paint its archive-name input")
	}
	editor := state.EditorFor(fieldID)
	app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(editor)
	app.TextEvent{Kind: app.TextInsert, Text: "bad/name.zip"}.Apply(editor)
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogCompress || view.dialogError == "" {
		t.Fatal("invalid archive filename was accepted")
	}
	var command string
	fake.mu.Lock()
	fake.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
		command = cmd
		remote.mu.Lock()
		remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: "docs.zip", size: 100, mode: 0o644, when: time.Now()})
		remote.mu.Unlock()
		return nil, nil
	}
	fake.mu.Unlock()
	app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(editor)
	app.TextEvent{Kind: app.TextInsert, Text: "docs.zip"}.Apply(editor)
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && !view.extracting && len(view.rows) == 3 })
	if !strings.Contains(command, "zip -qr") || !strings.Contains(command, "'/home/test/docs.zip'") || !strings.Contains(command, "-- 'docs'") {
		t.Fatalf("remote command = %s", command)
	}
	if len(view.transfers) != 0 || view.errorText != "" || len(state.fileNotices.items) != 1 || !strings.Contains(state.fileNotices.items[0].detail, "docs.zip") {
		t.Fatalf("compression unexpectedly transferred a file or failed: %q", view.status)
	}
}

func TestRemoteSelectionCompressesTogetherOnTheServer(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	view := session.files
	view.selectRow(sftpRowIndex(t, view, "notes.txt"), 0)
	view.selectRow(sftpRowIndex(t, view, "docs"), gfx.ModifierMeta)
	state.sftpMenu = sftpMenu{open: true, session: session.ID, at: gfx.Point{X: 80, Y: 140}}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	item, ok := menuHit(&canvas, state, hitSFTPMenuCompress)
	if !ok || item.Disabled {
		t.Fatal("a remote selection has no Compress menu item")
	}
	chooseMenu(t, state, hitSFTPMenuCompress)
	if view.dialog != sftpDialogCompress || view.dialogEditor.String() != "test.tar.gz" {
		t.Fatalf("compression dialog = %v, name = %q", view.dialog, view.dialogEditor.String())
	}
	if len(view.dialogEntries) != 2 {
		t.Fatalf("compression dialog entries = %d", len(view.dialogEntries))
	}
	var command string
	fake.mu.Lock()
	fake.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
		command = cmd
		remote.mu.Lock()
		remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: "test.tar.gz", size: 100, mode: 0o644, when: time.Now()})
		remote.mu.Unlock()
		return nil, nil
	}
	fake.mu.Unlock()
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && !view.extracting })
	if !strings.Contains(command, "tar -czf") ||
		(!strings.Contains(command, "'docs' 'notes.txt'") && !strings.Contains(command, "'notes.txt' 'docs'")) {
		t.Fatalf("remote command packs the wrong entries: %s", command)
	}
	if !strings.Contains(command, "cd -- '/home/test'") {
		t.Fatalf("remote command does not pack from the folder: %s", command)
	}
	if len(state.fileNotices.items) != 1 || !strings.Contains(state.fileNotices.items[0].detail, "2 items") || !strings.Contains(state.fileNotices.items[0].detail, "test.tar.gz") {
		t.Fatalf("compression completion notice = %+v", state.fileNotices.items)
	}
}

func TestSFTPCompressFormatKeepsTheEditedName(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	view := session.files
	view.selectRow(sftpRowIndex(t, view, "notes.txt"), 0)
	view.selectRow(sftpRowIndex(t, view, "docs"), gfx.ModifierMeta)
	state.Click(hitSFTPCompress)
	clickHostChoice(t, state, "ZIP")
	if got := view.dialogEditor.String(); got != "test.zip" {
		t.Fatalf("switching the suggested archive to ZIP named it %q", got)
	}
	for _, tc := range []struct{ name, format, want string }{
		{"日志.周报.TGZ", "tar.gz", "日志.周报.TGZ"},
		{"日志.周报.TGZ", "ZIP", "日志.周报.zip"},
		{"日志.周报.ZIP", "tar.gz", "日志.周报.tar.gz"},
		{"report.v2", "ZIP", "report.v2.zip"},
		{"報告.TAR.GZ ", "ZIP", "報告.zip "},
	} {
		view.dialogEditor.SetSelection(text.Range{End: view.dialogEditor.RuneCount()})
		view.dialogEditor.Insert(tc.name)
		clickHostChoice(t, state, tc.format)
		if got := view.dialogEditor.String(); got != tc.want {
			t.Fatalf("choosing %s for %q produced %q, want %q", tc.format, tc.name, got, tc.want)
		}
	}
	var command string
	fake.mu.Lock()
	fake.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
		command = cmd
		return nil, nil
	}
	fake.mu.Unlock()
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && !view.extracting })
	if !strings.Contains(command, "zip -qr") || !strings.Contains(command, "'/home/test/報告.zip'") ||
		!strings.Contains(command, "'docs'") || !strings.Contains(command, "'notes.txt'") {
		t.Fatalf("compressed selection using %s", command)
	}
}

func TestRemoteFileContextMenuCompresses(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	state.sftpMenu = sftpMenu{open: true, session: session.ID, at: gfx.Point{X: 80, Y: 140}}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if item, ok := menuHit(&canvas, state, hitSFTPMenuCompress); !ok || item.Disabled {
		t.Fatal("a remote file has no Compress menu item")
	}
	chooseMenu(t, state, hitSFTPMenuCompress)
	if view.dialog != sftpDialogCompress || view.dialogEditor.String() != "notes.txt.tar.gz" {
		t.Fatalf("compression dialog = %v, name = %q", view.dialog, view.dialogEditor.String())
	}
}

func TestSelectionWithASymbolicLinkCannotCompress(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	if err := remote.Symlink("/home/test/docs", "/home/test/current"); err != nil {
		t.Fatal(err)
	}
	view := session.files
	if !view.worker.List(view.path) {
		t.Fatal("list was not queued")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.rows) == 3 })
	view.selectRow(sftpRowIndex(t, view, "current"), 0)
	state.sftpMenu = sftpMenu{open: true, session: session.ID, at: gfx.Point{X: 80, Y: 140}}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := menuHit(&canvas, state, hitSFTPMenuCompress); ok {
		t.Fatal("a symbolic link was offered for compression")
	}
}

func TestArchiveFailureNoticePreservesReasonAfterLongPath(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.setLanguage(i18n.Chinese)
	view := session.files
	view.busy, view.extracting, view.archiveSequence = true, true, 1
	directory := "/home/test/" + strings.Repeat("very-long-directory/", 20)
	state.finishSFTPArchive(session.ID, view, 1, directory, []string{"中文.zip"}, "destination", false, []byte(archiveMissingTool+"unzip\n"), errors.New("exit 127"), false)
	if len(state.fileNotices.items) != 1 {
		t.Fatalf("archive notices = %d", len(state.fileNotices.items))
	}
	detail := state.fileNotices.items[0].detail
	if !strings.Contains(detail, "服务器未安装 unzip") || !strings.Contains(detail, "中文.zip") || !strings.Contains(detail, "…") {
		t.Fatalf("long-path archive notice lost its path or reason: %q", detail)
	}
}

func TestArchiveFailuresUseGlobalLocalizedNotices(t *testing.T) {
	for _, compress := range []bool{false, true} {
		for _, test := range []struct {
			output, want string
			err          error
		}{
			{archiveMissingTool + "unzip\n", "服务器未安装 unzip", errors.New("exit 127")},
			{archiveExists + "\n", "/home/test/destination", errors.New("exit 17")},
			{"bad CRC in archive\n", "bad CRC", errors.New("exit 2")},
			{"", "permission denied", os.ErrPermission},
			{"", "已取消", context.Canceled},
		} {
			t.Run(test.want, func(t *testing.T) {
				state, session, _, _ := openTestSFTP(t)
				state.setLanguage(i18n.Chinese)
				view := session.files
				view.busy, view.extracting, view.archiveSequence = !compress, true, 1
				state.finishSFTPArchive(session.ID, view, 1, view.path, []string{"中文.zip"}, "destination", compress, []byte(test.output), test.err, false)
				if view.errorText != "" || view.busy || view.extracting || len(state.fileNotices.items) != 1 {
					t.Fatalf("archive error remained inline or did not settle: %q", view.errorText)
				}
				note := state.fileNotices.items[0]
				if !strings.Contains(note.detail, test.want) || !strings.Contains(note.detail, "/home/test/中文.zip") {
					t.Fatalf("global notice = %+v", note)
				}
				if test.err != context.Canceled && note.kind != components.ToastError {
					t.Fatal("failure is not an error toast")
				}
			})
		}
	}
}

func TestArchiveCompletionCannotChangeAReopenedPanelOrANewerTask(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	old := session.files
	old.busy, old.extracting, old.archiveSequence = true, true, 1
	replacement := &sftpView{busy: true, extracting: true, archiveSequence: 2}
	session.files = replacement
	state.finishSFTPArchive(session.ID, old, 1, "/home/test", []string{"old.zip"}, "old", false, nil, errors.New("old error"), false)
	state.finishSFTPArchive(session.ID, replacement, 1, "/home/test", []string{"old.zip"}, "old", false, nil, errors.New("old error"), false)
	if !replacement.busy || !replacement.extracting || len(state.fileNotices.items) != 0 {
		t.Fatal("an old completion changed a new panel or task")
	}
	session.files = old // the fixture owns and closes its worker
}

func TestArchiveCommandKeepsThePanelBusyDuringUnrelatedWorkerReplies(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	remote.mu.Lock()
	remote.entries[view.path] = append(remote.entries[view.path], workbenchFileInfo{name: "new.txt", mode: 0o644})
	remote.mu.Unlock()
	view.busy, view.extracting = true, true
	if !view.worker.List(view.path) {
		t.Fatal("list was not queued")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.rows) == 3 })
	if !view.busy {
		t.Fatal("a worker reply unlocked the panel during an archive command")
	}
	view.busy, view.extracting = false, false
}

func TestArchiveDialogIMEConfirmationDoesNotSubmit(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPCompress)
	view.dialogEditor.SetMarkedText("中文", text.Range{Start: 0, End: 2})
	state.Key(gfx.KeyEvent{Target: contextID(hitSFTPDialogField), Key: gfx.KeyEnter})
	if view.dialog != sftpDialogCompress || view.dialogError != "" || view.extracting {
		t.Fatal("confirming IME composition submitted the archive dialog")
	}
}

func TestArchiveCompletionTravelsWithItsPanelToAnotherWindow(t *testing.T) {
	source, sourceSession, fake, _ := openTestSFTP(t)
	target, targetSession, _, _ := openTestSFTP(t)
	started, release := make(chan struct{}), make(chan struct{})
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		close(started)
		<-release
		return []byte(archiveMissingTool + "zip"), errors.New("exit 127")
	}
	fake.mu.Unlock()
	view := sourceSession.files
	source.startSFTPArchive(sourceSession, view, view.path, []string{"docs"}, "docs.zip", "server command", true)
	<-started
	target.closeSFTP(targetSession)
	sourceSession.files = nil
	targetSession.files = view
	close(release)
	waitSFTP(t, target, targetSession, func(view *sftpView) bool { return !view.extracting })
	if len(source.fileNotices.items) != 0 || len(target.fileNotices.items) != 1 || view.busy {
		t.Fatal("archive completion did not reach the panel's current window")
	}
}
