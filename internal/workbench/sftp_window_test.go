//go:build windows || darwin || linux

package workbench

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

type sftpNativeHost struct {
	windows []*sftpNativeWindow
	scale   float64
	// referenceText lays the window out with the reference text metrics, which
	// a paint golden needs so its snapshot does not depend on the platform's
	// font engine.
	referenceText bool
}
type sftpNativeWindow struct {
	config app.Config
	view   *headless.Session
	closed func()
	done   bool
	shows  int
}

func (h *sftpNativeHost) OpenWindow(config app.Config, canvas *gfx.Canvas, closed func()) (app.WindowControl, error) {
	view, err := headless.Open(config, canvas, headless.Options{Scale: h.scale, ReferenceText: h.referenceText})
	if err != nil {
		return nil, err
	}
	w := &sftpNativeWindow{config: config, view: view, closed: closed}
	h.windows = append(h.windows, w)
	return w, nil
}
func (h *sftpNativeHost) AddStatusItem(app.StatusItemConfig) (app.StatusItemControl, error) {
	return nil, errors.New("not used")
}
func (h *sftpNativeHost) SetDockBadge(string) {}
func (h *sftpNativeHost) SetProgress(float32) {}

func (h *sftpNativeHost) Quit() {
	for _, w := range h.windows {
		w.Close()
	}
}
func (w *sftpNativeWindow) Close() {
	if !w.done {
		w.done = true
		w.view.Close()
		w.closed()
	}
}
func (w *sftpNativeWindow) Hide()                   {}
func (w *sftpNativeWindow) Show()                   { w.shows++ }
func (w *sftpNativeWindow) Frame() (gfx.Rect, bool) { return gfx.Rect{Width: 1200, Height: 800}, true }

func dualSFTPFixture(t *testing.T, scale float64) (*State, *sftpWindow, *workbenchSFTPRemote, *sftpNativeHost, string) {
	t.Helper()
	return dualSFTPFixtureWith(t, scale, false)
}

// dualSFTPReferenceFixture is dualSFTPFixture over the reference text metrics,
// for a golden that must not depend on the platform's font engine.
func dualSFTPReferenceFixture(t *testing.T, scale float64) (*State, *sftpWindow, *workbenchSFTPRemote, *sftpNativeHost, string) {
	t.Helper()
	return dualSFTPFixtureWith(t, scale, true)
}

func dualSFTPFixtureWith(t *testing.T, scale float64, referenceText bool) (*State, *sftpWindow, *workbenchSFTPRemote, *sftpNativeHost, string) {
	t.Helper()
	state, source, _, remote := openTestSFTP(t)
	host := &sftpNativeHost{scale: scale, referenceText: referenceText}
	app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
	t.Cleanup(func() { host.Quit(); app.UseApplicationRunner(nil) })
	var w *sftpWindow
	if err := app.RunApplication(func(application *app.Application) error {
		state.options.OpenContentWindow = application.OpenContentWindow
		state.openSFTPWindow(source)
		w = state.sftpWindows[source.ID]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w == nil {
		t.Fatal("no native transfer window")
	}
	if config := host.windows[0].config; config.MinWidth != sftpWindowMinWidth || config.MinHeight != sftpWindowMinHeight {
		t.Fatalf("transfer window lost its native size limits: %+v", config)
	}
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "中文上传.yml"), []byte("name: 中文\n"), 0600); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(filepath.Join(localDir, "destination"), 0700)
	os.Mkdir(filepath.Join(localDir, "tree"), 0700)
	os.WriteFile(filepath.Join(localDir, "tree", "leaf.txt"), []byte("nested file"), 0600)
	w.navigate(true, localDir)
	dualWait(t, state, w, host.windows[0].view, func() bool { return !w.view.busy && len(w.view.rows) == 2 && w.view.lfolder.path == localDir })
	return state, w, remote, host, localDir
}

// The transfer center lives in the main window even when the file window that
// started an upload is detached. A transfer change must wake both windows, or
// its row stays on "uploading" until the file window is closed.
func TestDetachedWindowTransferWakesTheMainWindow(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	host := &sftpNativeHost{scale: 1}
	app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
	t.Cleanup(func() { host.Quit(); app.UseApplicationRunner(nil) })

	var mainWakes atomic.Int32
	var w *sftpWindow
	if err := app.RunApplication(func(application *app.Application) error {
		state.options.OpenContentWindow = application.OpenContentWindow
		state.options.Invalidate = func() { mainWakes.Add(1) }
		state.openSFTPWindow(source)
		w = state.sftpWindows[source.ID]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w == nil {
		t.Fatal("no native transfer window")
	}
	dualWait(t, state, w, host.windows[0].view, func() bool { return !w.view.busy })

	local := filepath.Join(t.TempDir(), "upload.txt")
	if err := os.WriteFile(local, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	before := mainWakes.Load()
	if _, queued := w.view.worker.QueueUpload(local, "/home/test/upload.txt", false, sftpclient.ExistingFail); !queued {
		t.Fatal("upload was not queued")
	}
	if got := mainWakes.Load(); got <= before {
		t.Fatalf("detached transfer did not wake the main window: wakes %d -> %d", before, got)
	}
}

func dualWait(t *testing.T, state *State, w *sftpWindow, view *headless.Session, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		if done() {
			view.Rest()
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("dual pane did not settle: busy=%t status=%s error=%s", w.view.busy, w.view.status, w.view.errorText)
}

func dualRow(t *testing.T, w *sftpWindow, local bool, name string) gfx.ID {
	t.Helper()
	for i, row := range w.folder(local).rows {
		if row.entry.Name == name {
			return sftpWindowRows[sideIndex(local)].At(i)
		}
	}
	t.Fatal("missing row", name)
	return gfx.ID{}
}
func dualHit(t *testing.T, view *headless.Session, id gfx.ID) gfx.Rect {
	t.Helper()
	for _, h := range view.Snapshot().Hits {
		if h.ID == id && !h.Block {
			return h.Bounds
		}
	}
	// A row named by the scope it had before it was a List resolves through the
	// scope the List declared for it in the last paint.
	for side, scope := range sftpWindowRows {
		index, ok := id.In(scope)
		if !ok {
			continue
		}
		if listScope := sftpWindowListRows[side]; !listScope.IsZero() {
			want := listScope.At(index)
			for _, h := range view.Snapshot().Hits {
				if h.ID == want && !h.Block {
					return h.Bounds
				}
			}
		}
	}
	t.Fatal("missing hit", id)
	return gfx.Rect{}
}
func dualDrag(t *testing.T, view *headless.Session, source, target gfx.Rect) {
	t.Helper()
	x, y := source.X+30, source.Y+source.Height/2
	for _, step := range []func() error{func() error { return view.Press(x, y) }, func() error { return view.Move(x+10, y+2) }, func() error { return view.Move(target.X+30, target.Y+target.Height/2) }, func() error { return view.Release(target.X+30, target.Y+target.Height/2) }} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSFTPWindowNativeDragTransfersBothWaysAndKeepsConnection(t *testing.T) {
	state, w, remote, host, localDir := dualSFTPFixture(t, 1.25)
	view := host.windows[0].view
	settled := func(count int) bool {
		return len(w.view.transfers) == count && !sftpTransfersActive(w.view.transfers) &&
			!w.view.busy && !w.view.refreshAfterTransfers && w.pendingLocal == "" && !w.localRefresh
	}
	sourceID := w.session.ID
	state.activeSessionID = 0 // returning home must not retarget the independent window
	uploadListID := w.view.acceptedListID
	dualDrag(t, view, dualHit(t, view, dualRow(t, w, true, "中文上传.yml")), dualHit(t, view, dualRow(t, w, false, "docs")))
	// A completed transfer precedes its result and the automatic directory
	// refresh. The next gesture needs the refreshed list to be interactive.
	dualWait(t, state, w, view, func() bool { return settled(1) && w.view.acceptedListID != uploadListID })
	remote.mu.Lock()
	uploaded := bytes.Clone(remote.files["/home/test/docs/中文上传.yml"])
	remote.mu.Unlock()
	if string(uploaded) != "name: 中文\n" {
		t.Fatalf("upload missed the folder target: %q %+v", uploaded, w.view.transfers)
	}
	dualDrag(t, view, dualHit(t, view, dualRow(t, w, false, "notes.txt")), dualHit(t, view, dualRow(t, w, true, "destination")))
	dualWait(t, state, w, view, func() bool { return settled(2) })
	actual, err := os.ReadFile(filepath.Join(localDir, "destination", "notes.txt"))
	if err != nil || string(actual) != "hello world" {
		t.Fatalf("download missed target: %q %v", actual, err)
	}
	if w.session.ID != sourceID || w.view.path != "/home/test" {
		t.Fatal("drag changed locked source or navigated the drop folder")
	}
	if err := view.ClickLabel("tree"); err != nil {
		t.Fatal(err)
	}
	uploadListID = w.view.acceptedListID
	w.queueSelection(true)
	dualWait(t, state, w, view, func() bool { return settled(3) && w.view.acceptedListID != uploadListID })
	remote.mu.Lock()
	nested := string(remote.files["/home/test/tree/leaf.txt"])
	remote.mu.Unlock()
	if nested != "nested file" {
		t.Fatal("recursive directory upload failed", w.view.errorText)
	}
	remoteFolder := dualHit(t, view, dualRow(t, w, false, "docs"))
	view.Click(remoteFolder.X+25, remoteFolder.Y+10)
	w.queueSelection(false)
	dualWait(t, state, w, view, func() bool { return settled(4) })
	guide, err := os.ReadFile(filepath.Join(localDir, "docs", "guide.md"))
	if err != nil || string(guide) != "guide\n" {
		t.Fatal("recursive directory download failed", err)
	}
	if dir := os.Getenv("MOTTY_SFTP_WINDOW_SCREENSHOT_DIR"); dir != "" {
		os.MkdirAll(dir, 0700)
		view.Rest()
		view.Screenshot(filepath.Join(dir, "dual-transfer.png"))
	}
}

func TestSFTPWindowEscapeAndSameSideDropDoNotTransfer(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1.5)
	view := host.windows[0].view
	file := dualHit(t, view, dualRow(t, w, true, "中文上传.yml"))
	dualDrag(t, view, file, w.ui.list[0])
	if len(w.view.worker.Transfers(nil)) != 0 {
		t.Fatal("same-side drop queued a transfer")
	}
	view.Press(file.X+20, file.Y+10)
	view.Move(w.ui.list[1].X+20, w.ui.list[1].Y+100)
	view.Keys("escape")
	view.Release(w.ui.list[1].X+20, w.ui.list[1].Y+100)
	if len(w.view.worker.Transfers(nil)) != 0 || w.drag.active {
		t.Fatal("Escape failed to cancel drag")
	}
	state.activeSessionID = w.session.ID
	source, _ := state.sessionByIDPointer(w.session.ID)
	state.openSFTPWindow(source)
	if len(host.windows) != 1 || host.windows[0].shows != 1 {
		t.Fatal("repeated entry created another window")
	}
}

func TestSFTPWindowConflictNeedsConfirmation(t *testing.T) {
	state, w, remote, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	file := filepath.Join(dir, "notes.txt")
	os.WriteFile(file, []byte("new content"), 0600)
	w.queueEntries(true, []sftpclient.Entry{{Name: "notes.txt"}}, dir, w.view.path)
	dualWait(t, state, w, view, func() bool {
		return len(w.view.transfers) == 1 && w.view.transfers[0].State == sftpclient.TransferFailed && len(w.view.conflictPrompt.targets) == 1
	})
	remote.mu.Lock()
	before := string(remote.files["/home/test/notes.txt"])
	remote.mu.Unlock()
	if before != "hello world" {
		t.Fatal("conflict overwrote without confirmation")
	}
	view.Keys("escape")
	if len(w.view.conflictPrompt.targets) != 0 {
		t.Fatal("Escape did not dismiss the quick conflict prompt")
	}
	index := state.transfers.byTask[transferKey{w.view, w.view.transfers[0].ID}]
	dualClickID(t, view, tree.MountID(sftpWindowQueueActions, hitTransfersReplace.At(state.transfers.entries[index].id)))
	dualWait(t, state, w, view, func() bool { return len(w.view.transfers) == 1 && !sftpTransfersActive(w.view.transfers) })
	remote.mu.Lock()
	after := string(remote.files["/home/test/notes.txt"])
	remote.mu.Unlock()
	if after != "new content" {
		t.Fatal("confirmed replacement failed", after, w.view.errorText)
	}
}

type selectiveStalledSFTPRemote struct {
	*workbenchSFTPRemote
	stalledName         string
	opened, release     chan struct{}
	openOnce, closeOnce sync.Once
}

func (r *selectiveStalledSFTPRemote) OpenTransferFile(name string, flags int) (sftpclient.TransferFile, error) {
	if strings.Contains(name, r.stalledName) && flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		r.openOnce.Do(func() { close(r.opened) })
		<-r.release
	}
	return r.workbenchSFTPRemote.OpenTransferFile(name, flags)
}

func (r *selectiveStalledSFTPRemote) Close() error {
	r.closeOnce.Do(func() { close(r.release) })
	return nil
}

func TestSFTPUploadRefreshesDirectoryWhileOtherTransfersActive(t *testing.T) {
	state, w, remote, host, localDir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	if err := os.WriteFile(filepath.Join(localDir, "fast.txt"), []byte("fast payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "slow.txt"), []byte("slow payload"), 0600); err != nil {
		t.Fatal(err)
	}
	w.view.worker.Close()
	stalled := &selectiveStalledSFTPRemote{
		workbenchSFTPRemote: remote,
		stalledName:         "slow.txt",
		opened:              make(chan struct{}),
		release:             make(chan struct{}),
	}
	t.Cleanup(func() { stalled.Close() })
	w.view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return stalled, nil }, w.window.Invalidate)

	w.queueEntries(true, []sftpclient.Entry{{Name: "fast.txt"}, {Name: "slow.txt"}}, localDir, w.view.path)

	select {
	case <-stalled.opened:
	case <-time.After(3 * time.Second):
		t.Fatal("slow upload did not start")
	}

	fastCompletedAndListed := func() bool {
		completed := false
		for _, tr := range w.view.transfers {
			if strings.Contains(tr.Source, "fast.txt") && tr.State == sftpclient.TransferCompleted {
				completed = true
				break
			}
		}
		if !completed {
			return false
		}
		for _, row := range w.folder(false).rows {
			if row.entry.Name == "fast.txt" {
				return true
			}
		}
		return false
	}
	dualWait(t, state, w, view, fastCompletedAndListed)

	// fast.txt finished uploading while slow.txt is still active.
	if !sftpTransfersActive(w.view.transfers) {
		t.Fatal("expected slow transfer to still be active")
	}

	// Release slow upload and verify everything settles with both files listed.
	stalled.Close()
	dualWait(t, state, w, view, func() bool {
		return len(w.view.transfers) == 2 && !sftpTransfersActive(w.view.transfers) &&
			!w.view.busy && !w.view.refreshAfterTransfers && w.pendingLocal == "" && !w.localRefresh
	})
	slowFound := false
	for _, row := range w.folder(false).rows {
		if row.entry.Name == "slow.txt" {
			slowFound = true
			break
		}
	}
	if !slowFound {
		t.Fatal("remote listing missing slow.txt after completion")
	}
}

type stalledSFTPRemote struct {
	*workbenchSFTPRemote
	opened, release     chan struct{}
	openOnce, closeOnce sync.Once
}

func (r *stalledSFTPRemote) OpenTransferFile(name string, flags int) (sftpclient.TransferFile, error) {
	if flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		r.openOnce.Do(func() { close(r.opened) })
		<-r.release
		return nil, os.ErrClosed
	}
	return r.workbenchSFTPRemote.OpenTransferFile(name, flags)
}
func (r *stalledSFTPRemote) Close() error { r.closeOnce.Do(func() { close(r.release) }); return nil }

// queueHitPainted reports whether a queue control is in the last paint.
func queueHitPainted(view *headless.Session, id gfx.ID) bool {
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id && !hit.Block {
			return true
		}
	}
	return false
}

// A batch upload that meets existing destinations puts one conflict choice in
// the window's own queue, matching the transfer center's bulk recovery instead
// of asking for every file separately.
func TestSFTPWindowQueueResolvesAllConflicts(t *testing.T) {
	state, w, remote, host, localDir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	for _, name := range []string{"notes.txt", "dup.txt"} {
		if err := os.WriteFile(filepath.Join(localDir, name), []byte("new "+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{
		name: "dup.txt", size: 3, mode: 0o644, when: time.Unix(1_700_000_400, 0),
	})
	remote.files["/home/test/dup.txt"] = []byte("old")
	remote.mu.Unlock()
	w.queueEntries(true, []sftpclient.Entry{{Name: "notes.txt"}, {Name: "dup.txt"}}, localDir, w.view.path)
	settled := func() bool {
		return len(w.view.transfers) == 2 && !sftpTransfersActive(w.view.transfers) &&
			!w.view.busy && !w.view.refreshAfterTransfers && w.pendingLocal == "" && !w.localRefresh
	}
	dualWait(t, state, w, view, settled)
	if w.queueCount() != 2 || w.ui.queueConflicts != 2 {
		t.Fatalf("queue did not report both conflicts: count=%d conflicts=%d", w.queueCount(), w.ui.queueConflicts)
	}
	view.Rest()
	if !queueHitPainted(view, hitSFTPQueueReplaceAll) || !queueHitPainted(view, hitSFTPQueueSkipAll) {
		t.Fatal("the queue did not paint its conflict choices")
	}

	// Overwriting asks first, the same two-step the transfer center uses.
	w.click(hitSFTPQueueReplaceAll)
	if len(w.ui.queueBatch.targets) != 2 {
		t.Fatalf("replace all captured %d targets", len(w.ui.queueBatch.targets))
	}
	if w.ui.queueBatch.action != state.messages.Transfers.Replace {
		t.Fatalf("replace all described itself as %q", w.ui.queueBatch.action)
	}
	w.click(hitSFTPQueueReplaceCancel)
	if len(w.ui.queueBatch.targets) != 0 {
		t.Fatal("canceling the confirmation left the batch pending")
	}

	w.click(hitSFTPQueueReplaceAll)
	w.click(hitSFTPQueueReplaceConfirm)
	dualWait(t, state, w, view, func() bool {
		return settled() && w.ui.queueConflicts == 0
	})
	remote.mu.Lock()
	notes, dup := string(remote.files["/home/test/notes.txt"]), string(remote.files["/home/test/dup.txt"])
	remote.mu.Unlock()
	if notes != "new notes.txt" || dup != "new dup.txt" {
		t.Fatalf("replace all did not upload both files: notes=%q dup=%q", notes, dup)
	}
}

func TestSFTPWindowQueueSkipsAllConflicts(t *testing.T) {
	state, w, remote, host, localDir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	if err := os.WriteFile(filepath.Join(localDir, "notes.txt"), []byte("new notes"), 0600); err != nil {
		t.Fatal(err)
	}
	w.queueEntries(true, []sftpclient.Entry{{Name: "notes.txt"}}, localDir, w.view.path)
	dualWait(t, state, w, view, func() bool {
		return len(w.view.transfers) == 1 && !sftpTransfersActive(w.view.transfers) &&
			!w.view.busy && !w.view.refreshAfterTransfers && w.pendingLocal == "" && !w.localRefresh
	})
	if w.queueCount() != 1 || w.ui.queueConflicts != 1 {
		t.Fatalf("queue did not report the conflict: count=%d conflicts=%d", w.queueCount(), w.ui.queueConflicts)
	}
	w.click(hitSFTPQueueSkipAll)
	dualWait(t, state, w, view, func() bool {
		return !sftpTransfersActive(w.view.transfers) && w.ui.queueConflicts == 0
	})
	remote.mu.Lock()
	notes := string(remote.files["/home/test/notes.txt"])
	remote.mu.Unlock()
	if notes != "hello world" {
		t.Fatalf("skip all overwrote the destination: %q", notes)
	}
}

func TestSFTPWindowCloseConfirmsAndDoesNotCloseSourceConnection(t *testing.T) {
	state, w, remote, host, dir := dualSFTPFixture(t, 1.5)
	view := host.windows[0].view
	w.view.worker.Close()
	stalled := &stalledSFTPRemote{workbenchSFTPRemote: remote, opened: make(chan struct{}), release: make(chan struct{})}
	w.view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return stalled, nil }, w.window.Invalidate)
	w.queueEntries(true, []sftpclient.Entry{{Name: "中文上传.yml"}}, dir, w.view.path)
	select {
	case <-stalled.opened:
	case <-time.After(3 * time.Second):
		t.Fatal("upload did not start")
	}
	w.window.RequestClose()
	view.Rest()
	if !w.closeConfirm || w.window.Closed() {
		t.Fatal("active transfers were closed without confirmation")
	}
	w.click(hitSFTPWindowCloseCancel)
	if w.closeConfirm || w.closed {
		t.Fatal("cancel closed the transfer window")
	}
	quit := false
	if !state.ConfirmDocumentClose(func() { quit = true }) || quit {
		t.Fatal("application quit bypassed active transfer confirmation")
	}
	w.click(hitSFTPWindowCloseConfirm)
	select {
	case <-w.view.worker.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("window worker leaked after close")
	}
	if !w.closed || !quit || len(state.sftpWindows) != 0 {
		t.Fatal("close chain did not finish")
	}
	source, _ := state.sessionByIDPointer(w.session.ID)
	conn := source.conn.(*fakeConn)
	conn.mu.Lock()
	canceled := conn.canceled
	conn.mu.Unlock()
	if canceled != 0 || source.files == nil || source.files.worker == nil {
		t.Fatal("closing SFTP canceled the shared source connection")
	}
}

// A remote name that Windows rejects must not become the local destination:
// the transfer window used to pass the raw name to the worker, so a file named
// with a colon failed at CreateFile on Windows. The docked panel, the clipboard
// and the download command all went through SafeLocalName; this window is the
// same path and must not be the exception.
func TestSFTPWindowDownloadKeepsLocalNamesUsable(t *testing.T) {
	state, w, remote, host, localDir := dualSFTPFixture(t, 1)
	const name = "CustomerCompany_2026-11-19 18:26:51.xlsx"
	const content = "report"
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{
		name: name, size: int64(len(content)), mode: 0o644, when: time.Unix(1_700_000_300, 0),
	})
	remote.files["/home/test/"+name] = []byte(content)
	remote.mu.Unlock()
	w.queueEntries(false, []sftpclient.Entry{{Name: name}}, "/home/test", localDir)
	dualWait(t, state, w, host.windows[0].view, func() bool {
		return len(w.view.transfers) == 1 && !sftpTransfersActive(w.view.transfers) &&
			!w.view.busy && !w.view.refreshAfterTransfers && w.pendingLocal == "" && !w.localRefresh
	})
	safe := sftpclient.SafeLocalName(name)
	if safe == name {
		t.Fatalf("test name %q is already local-safe", name)
	}
	got, err := os.ReadFile(filepath.Join(localDir, safe))
	if err != nil || string(got) != content {
		t.Fatalf("download did not land under the safe name %q: %q %v (transfers %+v)", safe, got, err, w.view.transfers)
	}
	if _, err := os.Stat(filepath.Join(localDir, name)); err == nil {
		t.Fatalf("download kept the local-unsafe name %q", name)
	}
}

func TestSFTPWindowCompressFormatPicker(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	w.view.selectRow(sftpRowIndex(t, w.view, "notes.txt"), 0)
	w.fileAction(false, hitSFTPCompress)
	window := host.windows[0].view
	if err := window.Frame(); err != nil {
		t.Fatal(err)
	}
	if err := window.ClickLabel("ZIP"); err != nil {
		t.Fatal(err)
	}
	if got := w.view.dialogEditor.String(); got != "notes.txt.zip" {
		t.Fatalf("window archive name = %q", got)
	}
	if err := window.Keys("left"); err != nil {
		t.Fatal(err)
	}
	if got := w.view.dialogEditor.String(); got != "notes.txt.tar.gz" {
		t.Fatalf("keyboard format choice named the archive %q", got)
	}
	w.click(hitSFTPDialogCancel)
	w.fileAction(false, hitSFTPCompress)
	if got := w.view.dialogEditor.String(); got != "notes.txt.tar.gz" {
		t.Fatalf("reopened archive name = %q", got)
	}
}

func TestSFTPWindowLayoutAndEntryAtDisplayScales(t *testing.T) {
	for _, scale := range []float64{1, 1.25, 1.5, 1.75, 2} {
		t.Run(fmt.Sprintf("%.2f", scale), func(t *testing.T) {
			state, w, _, host, _ := dualSFTPFixture(t, scale)
			state.setLanguage(i18n.Chinese)
			view := host.windows[0].view
			if config := host.windows[0].config; config.WindowMode != app.WindowCustomTitlebar || config.TitlebarHeight != standaloneTitlebarHeight {
				t.Fatalf("transfer window lost its custom titlebar: %+v", config)
			}
			for _, light := range []bool{false, true} {
				if light {
					state.setAppearance(appearanceLight)
				}
				for _, size := range []gfx.Size{{Width: 640, Height: 360}, {Width: 820, Height: 500}, {Width: 1200, Height: 800}} {
					if err := view.Resize(int(size.Width), int(size.Height)); err != nil {
						t.Fatal(err)
					}
					view.Rest()
					for _, bounds := range w.ui.list {
						// The panes sit under the window's own titlebar, never over it.
						if bounds.Width < 150 || bounds.Height < 60 || bounds.X < 0 || bounds.Y < standaloneTitlebarHeight || bounds.X+bounds.Width > size.Width || bounds.Y+bounds.Height > size.Height {
							t.Fatal("pane escaped viewport", scale, size, bounds)
						}
					}
					if w.ui.list[0].X+w.ui.list[0].Width > w.ui.list[1].X {
						t.Fatal("file lists overlap")
					}
				}
			}
			// The entry stands below the file control in a rail; the files tools
			// start in the top bar, so put them in one.
			state.placePanelTools(toolbarTerminal, []string{"files", "file-transfer"}, state.railToolbarDockZoneFor(toolbarTerminal, "files"))
			state.toolbarDockChanged()
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
			var entry, files gfx.Rect
			source, _ := state.sessionByIDPointer(w.session.ID)
			for _, hit := range canvas.Hits() {
				if hit.ID == hitSFTPDetach && pointInRect(hit.Bounds.X, hit.Bounds.Y, state.contextRect) {
					t.Fatal("standalone entry still lives in side panel")
				}
				local, ok := tree.Local(paneMount(source), hit.ID)
				if !ok {
					local = hit.ID
				}
				if local == hitSFTPDetach {
					entry = hit.Bounds
				}
				if local == hitSFTPOpen {
					files = hit.Bounds
				}
			}
			if entry.Width == 0 || files.Width == 0 || entry.X != files.X || entry.Y < files.Y+files.Height {
				t.Fatal("independent-window entry is not below the file control in the right tool rail", entry, files)
			}
			if dir := os.Getenv("MOTTY_SFTP_WINDOW_SCREENSHOT_DIR"); dir != "" {
				os.MkdirAll(dir, 0700)
				view.Screenshot(filepath.Join(dir, fmt.Sprintf("dual-%.2f.png", scale)))
			}
		})
	}
}

func TestSFTPWindowMultiSelectQueueScrollAndSystemDrop(t *testing.T) {
	state, w, remote, host, dir := dualSFTPFixture(t, 2)
	view := host.windows[0].view
	for index := range 18 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("batch-%02d.txt", index)), []byte("batch content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w.navigate(true, dir)
	view.Rest()
	file := dualHit(t, view, dualRow(t, w, true, "batch-00.txt"))
	view.Click(file.X+25, file.Y+10)
	modifier := gfx.ModifierControl
	if runtime.GOOS == "darwin" {
		modifier = gfx.ModifierMeta
	}
	if handled, err := view.Driver().ShortcutChord(modifier, 'a'); err != nil || !handled {
		t.Fatal("select all failed", err)
	}
	blankTarget := w.ui.list[1]
	blankTarget.Y += blankTarget.Height - 30
	blankTarget.Height = 20
	dualDrag(t, view, file, blankTarget)
	dualWait(t, state, w, view, func() bool {
		return len(w.view.transfers) == 21 && !sftpTransfersActive(w.view.transfers) && !w.view.busy && !w.view.refreshAfterTransfers
	})
	if err := view.Resize(640, 360); err != nil {
		t.Fatal(err)
	}
	view.Rest()
	if w.ui.queueScroll == nil || w.ui.queueScroll.Max() <= 0 {
		t.Fatal("batch queue has no scrollbar")
	}
	bounds := w.ui.queueBounds
	if err := view.Scroll(gfx.ScrollEvent{X: bounds.X + 20, Y: bounds.Y + 20, DeltaY: 10000}); err != nil {
		t.Fatal(err)
	}
	if w.ui.queueScroll.Offset != w.ui.queueScroll.Max() {
		t.Fatalf("queue failed to reach older/later items: offset %.1f max %.1f", w.ui.queueScroll.Offset, w.ui.queueScroll.Max())
	}
	oldest := w.ui.queueEntries[len(w.ui.queueEntries)-1]
	dualHit(t, view, sftpWindowQueueRows.At(state.transfers.entries[oldest].id))
	for _, bounds := range w.ui.list {
		if bounds.Y+bounds.Height > w.ui.size.Height {
			t.Fatal("queue pushed file list outside the window")
		}
	}
	external := filepath.Join(t.TempDir(), "external.txt")
	os.WriteFile(external, []byte("external drop"), 0600)
	target := dualHit(t, view, dualRow(t, w, false, "docs"))
	// The row can be clipped by the bottom of a short list, so aim at the middle
	// of what is actually visible rather than a fixed depth from its top.
	if accepted, err := view.Drop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: target.X + 25, Y: target.Y + target.Height/2, Paths: []string{external}}); err != nil || !accepted {
		t.Fatal("native system drop refused", err)
	}
	dualWait(t, state, w, view, func() bool { return len(w.view.transfers) == 22 && !sftpTransfersActive(w.view.transfers) })
	remote.mu.Lock()
	actual := string(remote.files["/home/test/docs/external.txt"])
	remote.mu.Unlock()
	if actual != "external drop" {
		t.Fatal("system drop missed remote folder", w.view.transfers[len(w.view.transfers)-1])
	}
}

func TestSFTPWindowRefreshCannotRetargetAnActiveDrag(t *testing.T) {
	for _, external := range []bool{false, true} {
		t.Run(fmt.Sprintf("system-drop-%t", external), func(t *testing.T) {
			state, w, remote, host, dir := dualSFTPFixture(t, 1.5)
			view := host.windows[0].view
			target := dualHit(t, view, dualRow(t, w, false, "docs"))
			x, y := target.X+25, target.Y+10
			if external {
				if accepted, err := view.Drop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: x, Y: y}); err != nil || !accepted {
					t.Fatal("system drag refused", err)
				}
			} else {
				source := dualHit(t, view, dualRow(t, w, true, "中文上传.yml"))
				view.Press(source.X+25, source.Y+10)
				view.Move(x, y)
			}
			entries := []sftpclient.Entry{{Name: "aaa", Mode: os.ModeDir | 0755}}
			for _, row := range w.view.rows {
				entries = append(entries, row.entry)
			}
			state.showSFTPListing(w.view, w.view.path, entries)
			view.Rest()
			if w.view.rows[0].entry.Name != "docs" {
				t.Fatal("refresh moved the highlighted destination during a drag")
			}
			if external {
				view.Drop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: x, Y: y, Paths: []string{filepath.Join(dir, "中文上传.yml")}})
			} else {
				view.Release(x, y)
			}
			if w.view.rows[0].entry.Name != "aaa" {
				t.Fatal("deferred refresh was not applied on release")
			}
			dualWait(t, state, w, view, func() bool { return len(w.view.transfers) == 1 && !sftpTransfersActive(w.view.transfers) })
			remote.mu.Lock()
			actual := string(remote.files["/home/test/docs/中文上传.yml"])
			remote.mu.Unlock()
			if actual != "name: 中文\n" {
				t.Fatal("refresh changed the captured destination")
			}
		})
	}
}

func TestSFTPWindowPreviewAndAsyncLocalPathUseWindowContext(t *testing.T) {
	state, w, remote, host, dir := dualSFTPFixture(t, 1.25)
	view := host.windows[0].view
	notes := dualHit(t, view, dualRow(t, w, false, "notes.txt"))
	if err := view.DoubleClick(notes.X+30, notes.Y+10); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return len(host.windows) == 2 })
	var document *fileDocument
	for _, d := range state.fileWindows.documents {
		document = d
	}
	if document == nil || document.original != "hello world" || document.source != w.session.Title+" · "+w.session.Address {
		t.Fatal("preview did not bind the transfer window's source")
	}
	document.window.Close()
	unsupported := filepath.Join(dir, "unsupported.pdf")
	os.WriteFile(unsupported, []byte("%PDF-1.7"), 0600)
	w.navigate(true, dir)
	view.Rest()
	for index, row := range w.view.lfolder.rows {
		if row.entry.Name == "unsupported.pdf" {
			w.openEntry(true, index)
		}
	}
	dualWait(t, state, w, view, func() bool { return len(w.notices.items) > 0 })
	if len(state.fileNotices.items) != 0 {
		t.Fatal("file-open error appeared in the wrong window")
	}
	large := filepath.Join(dir, "中文目录")
	os.Mkdir(large, 0700)
	for index := range 513 {
		os.WriteFile(filepath.Join(large, fmt.Sprintf("file-%03d.conf", index)), nil, 0600)
	}
	dualClickID(t, view, sftpWindowPath[0])
	modifier := gfx.ModifierControl
	if runtime.GOOS == "darwin" {
		modifier = gfx.ModifierMeta
	}
	view.Driver().ShortcutChord(modifier, 'a')
	view.Type(large)
	view.Keys("enter")
	if w.pendingLocal == "" {
		t.Fatal("large folder was not marked pending")
	}
	before := len(w.view.worker.Transfers(nil))
	w.queueEntries(true, []sftpclient.Entry{{Name: "中文上传.yml"}}, dir, w.view.path)
	if len(w.view.worker.Transfers(nil)) != before {
		t.Fatal("pending directory allowed transfer to stale target")
	}
	dualWait(t, state, w, view, func() bool {
		return w.pendingLocal == "" && w.view.lfolder.path == large && len(w.view.lfolder.rows) == 513
	})
	remote.mu.Lock()
	stillOriginal := string(remote.files["/home/test/notes.txt"])
	remote.mu.Unlock()
	if stillOriginal != "hello world" {
		t.Fatal("preview/navigation changed remote content")
	}
}

// A detached transfer window is a server pane first: it shows the dotfiles a
// server lists by default, as the docked panel does.
func TestSFTPWindowShowsServerDotfilesByDefault(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	w := state.newSFTPWindow(source)
	if !w.view.sftpFolder.showHidden {
		t.Fatal("a detached transfer window hid the server's dotfiles")
	}
}

func sftpWindowRowIndex(t *testing.T, w *sftpWindow, local bool, name string) int {
	t.Helper()
	for i, row := range w.folder(local).rows {
		if row.entry.Name == name {
			return i
		}
	}
	t.Fatal("missing row", name)
	return -1
}

func sftpWindowPrimaryModifier() string {
	if runtime.GOOS == "darwin" {
		return "cmd"
	}
	return "ctrl"
}

// A Shift press chooses the range from the row chosen last and a Command or
// Control press toggles one row, as a file list does; the List carries the same
// choice, so the rows show what the model will act on.
func TestSFTPWindowListShiftAndPrimarySelection(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	for i := range 5 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("sel-%d.txt", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	w.navigate(true, dir)
	dualWait(t, state, w, view, func() bool { return !w.view.busy && w.pendingLocal == "" && len(w.view.lfolder.rows) >= 8 })
	folder := &w.view.lfolder
	first := sftpWindowRowIndex(t, w, true, "sel-0.txt")
	third := sftpWindowRowIndex(t, w, true, "sel-2.txt")
	dualClickID(t, view, dualRow(t, w, true, "sel-0.txt"))
	if err := view.KeyDown("shift"); err != nil {
		t.Fatal(err)
	}
	dualClickID(t, view, dualRow(t, w, true, "sel-2.txt"))
	if err := view.KeyUp("shift"); err != nil {
		t.Fatal(err)
	}
	from, to := min(first, third), max(first, third)
	for i := range folder.rows {
		want := i >= from && i <= to
		if folder.rows[i].selected != want || folder.list.Selection.Has(i) != want {
			t.Fatalf("Shift range row %d: selected=%t list=%t want %t", i, folder.rows[i].selected, folder.list.Selection.Has(i), want)
		}
	}
	// Primary (Command, Control elsewhere) takes one row out of the range.
	if err := view.KeyDown(sftpWindowPrimaryModifier()); err != nil {
		t.Fatal(err)
	}
	dualClickID(t, view, dualRow(t, w, true, "sel-1.txt"))
	if err := view.KeyUp(sftpWindowPrimaryModifier()); err != nil {
		t.Fatal(err)
	}
	toggle := sftpWindowRowIndex(t, w, true, "sel-1.txt")
	if folder.rows[toggle].selected || folder.list.Selection.Has(toggle) {
		t.Fatal("Primary click did not take the row out of the choice")
	}
	if !folder.rows[first].selected || !folder.rows[third].selected {
		t.Fatal("Primary click cleared the rest of the range")
	}
}

// A double click submits the row: the window opens it, entering a folder.
func TestSFTPWindowListDoubleClickOpensRow(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	row := dualHit(t, view, dualRow(t, w, false, "docs"))
	if err := view.DoubleClick(row.X+30, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return !w.view.busy && w.view.path == "/home/test/docs" })
}

// The List owns the offset; the custom scrollbar is drawn from it and its drag
// moves it, while the model fields the drop target reads follow.
func TestSFTPWindowListScrollbarOffset(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	for i := range 60 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("scroll-%02d.txt", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	w.navigate(true, dir)
	dualWait(t, state, w, view, func() bool { return !w.view.busy && w.pendingLocal == "" && len(w.view.lfolder.rows) >= 60 })
	folder := &w.view.lfolder
	scroll := folder.listScroll
	if scroll == nil {
		t.Fatal("the list has no scroll state")
	}
	if scroll.Max() <= 0 {
		t.Fatal("long folder has no scrollbar")
	}
	center := w.ui.list[0]
	if err := view.Scroll(gfx.ScrollEvent{X: center.X + 20, Y: center.Y + 20, DeltaY: 10000}); err != nil {
		t.Fatal(err)
	}
	if w.ui.offset[0] != scroll.Offset || w.ui.offset[0] != folder.scrollOffset || folder.first != int(scroll.Offset/sftpRowHeight) {
		t.Fatalf("wheel offset not carried by the List: ui=%v list=%v first=%d", w.ui.offset[0], scroll.Offset, folder.first)
	}
	if w.ui.offset[0] <= 0 {
		t.Fatal("wheel did not move the list")
	}
	// Hover the list so the page reveals its scrollbar, then drag the thumb up.
	if err := view.Move(center.X+center.Width-4, center.Y+20); err != nil {
		t.Fatal(err)
	}
	view.Rest()
	var bar gfx.Rect
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleSeparator && hit.Bounds.X+hit.Bounds.Width >= center.X+center.Width-1 && pointInRect(hit.Bounds.X+1, hit.Bounds.Y+1, center) {
			bar = hit.Bounds
			break
		}
	}
	if bar.Width <= 0 {
		t.Fatal("the file list has no vertical scrollbar")
	}
	before := scroll.Offset
	x, y := bar.X+bar.Width/2, bar.Y+bar.Height/2
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x, y-30); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x, y-30); err != nil {
		t.Fatal(err)
	}
	if scroll.Offset >= before || w.ui.offset[0] != scroll.Offset {
		t.Fatalf("scrollbar drag did not move the List: %v -> %v", before, scroll.Offset)
	}
}

// A system drop maps a List row to the folder it names through the window's
// offset, and the empty room below the rows to the folder on show.
func TestSFTPWindowListDropTargetMapsRows(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	docs := dualHit(t, view, dualRow(t, w, false, "docs"))
	local, target, row, valid := w.dropTarget(docs.X+20, docs.Y+docs.Height/2, true)
	index := sftpWindowRowIndex(t, w, false, "docs")
	if !valid || local || row != index || target != "/home/test/docs" {
		t.Fatalf("folder row drop = local %t row %d target %q valid %t", local, row, target, valid)
	}
	list := w.ui.list[1]
	local, target, row, valid = w.dropTarget(list.X+10, list.Y+list.Height-5, true)
	if !valid || local || row != -1 || target != "/home/test" {
		t.Fatalf("folder drop = local %t row %d target %q valid %t", local, row, target, valid)
	}
}

func (h *sftpNativeHost) Post(fn func()) {
	if fn != nil {
		fn()
	}
}

// snapshotMenuHit is the painted row of an open page menu named label.
func snapshotMenuHit(view *headless.Session, label string) (gfx.Hit, bool) {
	if label == "" {
		return gfx.Hit{}, false
	}
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleMenuItem && strings.HasPrefix(hit.Label, label) {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// dualHitLabel is dualHit for a page menu row, which the page names by its label.
func dualHitLabel(t *testing.T, view *headless.Session, label string) gfx.Rect {
	t.Helper()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	hit, ok := snapshotMenuHit(view, label)
	if !ok {
		t.Fatalf("no menu row named %q is painted", label)
	}
	return hit.Bounds
}

// dualClickMenuLabel clicks the painted row of an open page menu named label,
// as a user does.
func dualClickMenuLabel(t *testing.T, view *headless.Session, label string) {
	t.Helper()
	// The page declares an open menu in the repaint its opener asks for.
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	hit, ok := snapshotMenuHit(view, label)
	if !ok {
		var labels []string
		for _, h := range view.Snapshot().Hits {
			if h.Role == gfx.RoleMenuItem {
				labels = append(labels, h.Label)
			}
		}
		t.Fatalf("no menu row named %q is painted; have %q", label, labels)
	}
	if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
}

// menuRowsLabel is the label of the row a menu would paint for id.
func menuRowsLabel(rows menuRows, id gfx.ID) (string, bool) {
	for index := range rows.entries[:rows.count] {
		entry := &rows.entries[index]
		if entry.separator || entry.content != nil {
			continue
		}
		if entry.item.ID == id {
			return entry.item.Label, true
		}
	}
	return "", false
}

// windowMenuRowLabel is the label of the file list's context menu row for id.
func (w *sftpWindow) windowMenuRowLabel(id gfx.ID) string {
	label, _ := menuRowsLabel(w.windowMenuRows(), id)
	return label
}

// headerMenuRowLabel is the label of one pane's More menu row for id.
func (w *sftpWindow) headerMenuRowLabel(side int, id gfx.ID) string {
	label, _ := menuRowsLabel(w.headerMenuRows(side, w.ui.panes[side].bounds.Width), id)
	return label
}

// panelMenuRowLabel is the label of the docked panel's More menu row for id.
func (state *State) panelMenuRowLabel(view *sftpView, id gfx.ID) string {
	label, _ := menuRowsLabel(state.panelHeaderMenuRows(view.active(), view), id)
	return label
}

// canvasMenuHit is the painted row of an open page menu named label.
func canvasMenuHit(canvas *gfx.Canvas, label string) (gfx.Hit, bool) {
	if label == "" {
		return gfx.Hit{}, false
	}
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && strings.HasPrefix(hit.Label, label) {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// The press that follows an opening double click is a fresh click, not a third
// opening: a triple click on a folder enters it and then selects what lies under
// the pointer, as Finder and Explorer do.
func TestSFTPWindowTripleClickEntersOneFolderAndSelectsTheNext(t *testing.T) {
	state, w, _, host, localDir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	destination := filepath.Join(localDir, "destination")
	if err := os.MkdirAll(filepath.Join(destination, "inner", "deeper"), 0700); err != nil {
		t.Fatal(err)
	}
	row := dualHit(t, view, dualRow(t, w, true, "destination"))
	if err := view.Driver().ClickCount(row.X+30, row.Y+row.Height/2, 3); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return w.pendingLocal == "" && w.view.lfolder.path != localDir })
	// Let a second, unwanted navigation land before looking.
	for range 50 {
		state.Wake()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if got := w.view.lfolder.path; got != destination {
		t.Fatalf("a triple click ended in %q, want it to stay in the first folder %q", got, destination)
	}
	if !w.view.lfolder.rows[0].selected {
		t.Fatal("the press after the opening double click did not select the row under the pointer")
	}
}

// A transfer window opened from a terminal starts its remote side where the
// shell is, every time it is opened, not only when a follow report happens to
// be waiting for it (#2177). With following off it keeps its own start.
func TestTransferWindowOpensInTheTerminalsFolderEveryTime(t *testing.T) {
	state, _, fake, shell := liveSession(t)
	fake.mu.Lock()
	fake.sftp = &workbenchSFTPRemote{cwd: "/home/test", entries: map[string][]os.FileInfo{"/home/test": nil, "/srv/app": nil}}
	fake.mu.Unlock()
	session := &state.sessions[0]
	reportDirectory(state, session, shell, "/srv/app")

	host := &sftpNativeHost{scale: 1}
	app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
	t.Cleanup(func() { host.Quit(); app.UseApplicationRunner(nil) })
	open := func() *sftpWindow {
		t.Helper()
		var w *sftpWindow
		if err := app.RunApplication(func(application *app.Application) error {
			state.options.OpenContentWindow = application.OpenContentWindow
			state.openSFTPWindow(session)
			w = state.sftpWindows[session.ID]
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		view := host.windows[len(host.windows)-1].view
		dualWait(t, state, w, view, func() bool { return !w.view.busy && w.view.path != "" })
		// Let a follow report that was waiting for a panel land before looking.
		for range 20 {
			state.Wake()
			if err := view.Driver().Pump(); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}
	for attempt := 1; attempt <= 2; attempt++ {
		w := open()
		if w.view.path != "/srv/app" {
			t.Fatalf("opening %d showed %q, want the terminal's /srv/app", attempt, w.view.path)
		}
		host.windows[len(host.windows)-1].Close()
	}

	state.sftpFollowOff = true
	if w := open(); w.view.path != "/home/test" {
		t.Fatalf("with following off the window opened in %q, want the server's start /home/test", w.view.path)
	}
}

// waitExpandWindowTreePath walks the window's tree down to target, loading each
// ancestor on the way, and returns the target's node.
func waitExpandWindowTreePath(t *testing.T, state *State, w *sftpWindow, target string) *sftpTreeNode {
	t.Helper()
	parts := []string{}
	for part := target; part != "/" && part != "."; part = filepath.Dir(part) {
		parts = append([]string{filepath.Base(part)}, parts...)
	}
	current := "/"
	for _, part := range parts {
		current = filepath.Join(current, part)
		var node *sftpTreeNode
		waitWindowTree(t, state, w, func() bool {
			node = directoryTreeTestNode(w, true, current)
			return node != nil
		})
		if current == target {
			return node
		}
		node.expanded = true
		w.view.loadDirectoryTreeNode(0, node)
	}
	t.Fatalf("the window tree never reached %q", target)
	return nil
}

// waitWindowTree waits for a window tree state, pumping the window so its
// background loads land.
func waitWindowTree(t *testing.T, state *State, w *sftpWindow, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		state.Wake()
		w.window.Invalidate()
		if ready() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the window tree did not settle (target branch)")
}

func TestSFTPWindowDirectoryTreeRightClickLeavesTheFolderAlone(t *testing.T) {
	state, w, _, _, localDir := dualSFTPFixture(t, 1)
	w.click(sftpWindowTreeToggle[0])
	branch := filepath.Join(localDir, "tree")
	node := waitExpandWindowTreePath(t, state, w, branch)
	node.expanded = true
	w.view.loadDirectoryTreeNode(0, node)
	leafPath := filepath.Join(branch, "leaf.txt")
	waitWindowTree(t, state, w, func() bool {
		return directoryTreeTestNode(w, true, leafPath) != nil
	})
	node = directoryTreeTestNode(w, true, leafPath)
	folderBefore := w.folder(true).path
	w.openTreeEntryMenu(node, 0, gfx.Point{}, gfx.EventResult{})
	if !w.view.menuEntrySet || w.view.menuEntry.entry.Name != "leaf.txt" {
		t.Fatalf("the window tree menu did not take the row: set=%t entry=%q",
			w.view.menuEntrySet, w.view.menuEntry.entry.Name)
	}
	if w.folder(true).path != folderBefore {
		t.Fatalf("right-clicking a nested tree row moved the window folder: %q want %q",
			w.folder(true).path, folderBefore)
	}
	if directory := w.view.menuEntryDirectory(true, w.folder(true).path); directory != branch {
		t.Fatalf("the window menu acts in %q, want %q", directory, branch)
	}
}

func TestSFTPWindowDirectoryTreeKeyboardActsOnTheFocusedRow(t *testing.T) {
	state, w, _, host, localDir := dualSFTPFixture(t, 1)
	w.click(sftpWindowTreeToggle[0])
	branch := filepath.Join(localDir, "tree")
	node := waitExpandWindowTreePath(t, state, w, branch)
	node.expanded = true
	w.view.loadDirectoryTreeNode(0, node)
	leafPath := filepath.Join(branch, "leaf.txt")
	waitDirectoryTree(t, state, w, host.windows[0].view, func() bool {
		return directoryTreeTestNode(w, true, leafPath) != nil && directoryTreeIndex(w, true, leafPath) >= 0
	})
	leafIndex := directoryTreeIndex(w, true, leafPath)
	if leafIndex < 0 {
		t.Fatal("the leaf is not a visible window tree row")
	}

	// F2 renames the focused leaf, acting in the row's own parent.
	if result := w.key(gfx.KeyEvent{Target: w.directoryTree[0].tree.RowID(leafIndex), Key: gfx.KeyF2}); !result.Handled {
		t.Fatal("F2 on a focused window tree row was not handled")
	}
	if w.view.rename == nil || w.view.rename.directory != branch || w.view.rename.original != "leaf.txt" {
		t.Fatalf("F2 opened a rename of %q in %q, want leaf.txt in %q", w.view.rename.original, w.view.rename.directory, branch)
	}
	w.view.rename = nil
	w.view.menuEntrySet, w.view.menuEntryPanel = false, false
	w.view.menuDirectory = [2]string{}

	// Enter on the branch enters it, as the row's double click does.
	branchIndex := directoryTreeIndex(w, true, branch)
	if branchIndex < 0 {
		t.Fatal("the branch is not a visible window tree row")
	}
	if result := w.key(gfx.KeyEvent{Target: w.directoryTree[0].tree.RowID(branchIndex), Key: gfx.KeyEnter}); !result.Handled {
		t.Fatal("Enter on a focused window tree row was not handled")
	}
	dualWait(t, state, w, host.windows[0].view, func() bool { return w.view.lfolder.path == branch })
}
