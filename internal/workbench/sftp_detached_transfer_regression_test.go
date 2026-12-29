package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

type detachedTransferFixture struct {
	state         *State
	session       *Session
	w             *sftpWindow
	local, remote *sftpPaneTab
	server        *workbenchSFTPRemote
	dir           string
}

func withDetachedTransfers(t *testing.T, run func(detachedTransferFixture)) {
	t.Helper()
	withRemoteWindowApplication(t, func(a *app.Application, _ *remoteWindowHost) {
		state, session, w, local, remote, server, dir := openSFTPWorkspaceFixture(t)
		useTestApplication(state, a)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		run(detachedTransferFixture{state, session, w, local, remote, server, dir})
	})
}

func (f detachedTransferFixture) window(t *testing.T, width, height int, scale float64) *headless.Session {
	t.Helper()
	win, err := headless.Open(f.w.detachedConfig(width, height, nil), nil, headless.Options{Scale: scale})
	if err != nil {
		t.Fatal(err)
	}
	if err = win.Frame(); err != nil {
		win.Close()
		t.Fatal(err)
	}
	return win
}

func TestDetachedSFTPResumedTasksKeepOrigin(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, u := f.state, f.remote.view
		block := &blockingUploadRemote{workbenchSFTPRemote: testSFTPRemote(), release: make(chan struct{})}
		defer close(block.release)
		u.worker.Close()
		u.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return block, nil }, nil)
		c := &s.transfers
		c.nextID = 1
		file := filepath.Join(f.dir, "local.yml")
		c.entries = []transferEntry{{id: 1, origin: transferOriginMain, host: f.session.files.transferHost,
			snapshot: sftpclient.TransferSnapshot{ID: 10, State: sftpclient.TransferInterrupted, Operation: sftpclient.OperationUpload, Source: file, Destination: "/home/test/from-main.yml"}}}
		s.rebuildTransferCenter()
		s.resumeInterruptedTransfers(u)
		s.refreshSFTPTransfers(u)
		if c.entries[0].owner != u || s.queueSFTPUploadTo(u, file, false, "/home/test") == 0 {
			t.Fatal("failed to get both uploads on the same worker")
		}
		v := &f.w.transfers
		win := f.window(t, 1160, 740, 1)
		defer win.Close()
		driver := win.Driver()
		clickPaintedHit(t, driver, hitTransfersExpand)
		if !v.open || v.compact || v.visibleActive != 1 || c.active != 2 {
			t.Fatalf("expanded center open=%v compact=%v active=%d global=%d", v.open, v.compact, v.visibleActive, c.active)
		}
		for _, step := range []struct {
			id               gfx.ID
			paused, canceled bool
		}{
			{hitTransfersPause.At(2), true, false}, {hitTransfersPause.At(2), false, false},
			{hitTransfersPauseAll, true, false}, {hitTransfersPauseAll, false, false}, {hitTransfersCancelAll, false, true},
		} {
			clickPaintedHit(t, driver, step.id)
			if err := win.Frame(); err != nil {
				t.Fatal(err)
			}
			main, workspace := c.entries[0].snapshot.State, c.entries[1].snapshot.State
			if c.paused != v.paused || c.active != v.visibleActive+1 {
				t.Fatalf("global and scoped counts diverged: paused %d/%d active %d/%d", c.paused, v.paused, c.active, v.visibleActive)
			}
			if main != sftpclient.TransferRunning && main != sftpclient.TransferQueued ||
				(workspace == sftpclient.TransferPaused) != step.paused || (workspace == sftpclient.TransferCanceled) != step.canceled {
				t.Fatalf("action %v changed wrong worker records: main=%v workspace=%v", step.id, main, workspace)
			}
		}
		s.clickTransferCenterFor(v, hitTransfersCancel.At(1))
		if !transferActive(c.entries[0].snapshot) {
			t.Fatal("stale row hit canceled resumed main upload")
		}
		u.worker.CancelTransfer(c.entries[0].snapshot.ID)
		s.refreshSFTPTransfers(u)
		s.clickTransferCenterFor(v, hitTransfersClear)
		if c.entries[0].id != 1 || c.entries[0].removed {
			t.Fatal("scoped clear removed main history")
		}
	})
}

func TestDetachedSFTPClipboardOrigin(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, v := f.state, &f.w.transfers
		clip := sftpClipboard{view: f.session.files, sourceDir: "/home/test", entries: []sftpclient.Entry{{Name: "notes.txt"}, {Name: "missing.txt"}}}
		if !s.pasteRemoteClipboardToLocal(f.local.view, clip, f.dir) {
			t.Fatal("paste failed")
		}
		c := &s.transfers
		if c.open || !v.open || !v.compact || len(v.compactRows) != 2 || len(v.downloadView.reports) != 1 {
			t.Fatalf("paste: main=%v workspace=%v rows=%d reports=%d", c.open, v.open, len(v.compactRows), len(v.downloadView.reports))
		}
		report := v.downloadView.selected
		waitSFTPWorkspace(t, s, func() bool { return report.unfinished() == 0 })
		if report.completed != 1 || report.failed != 1 {
			t.Fatalf("wrong batch counts: %+v", report)
		}
		v.close()
		clip.view = f.remote.view
		clip.entries = clip.entries[:1]
		if !s.pasteRemoteClipboardToLocal(f.session.files, clip, t.TempDir()) {
			t.Fatal("reverse paste failed")
		}
		waitSFTPWorkspace(t, s, func() bool { return c.active == 0 })
		if !c.open || v.open || len(c.entries) != 3 || c.entries[2].origin != transferOriginMain || v.count != 2 {
			t.Fatal("single reverse paste was attributed to the workspace worker")
		}
		mainReport := &downloadReport{total: 2, completed: 2}
		c.downloads.add(mainReport)
		c.historyTrimmed = true
		s.describeTransferSummary()
		s.clickTransferCenterFor(v, hitTransfersCompactClear)
		if !c.historyTrimmed || len(c.entries) != 1 || c.entries[0].origin != transferOriginMain || !slices.Equal(c.downloads.reports, []*downloadReport{mainReport}) {
			t.Fatal("compact clear crossed workspace scope")
		}
		c.filter = transferFilterRunning
		s.clickTransferCenter(hitTransfersCompactClear)
		if c.historyTrimmed || len(c.entries) > 0 || len(c.downloads.reports) > 0 {
			t.Fatal("full-scope compact clear respected a hidden filter")
		}
	})
}

func TestDetachedSFTPDownloadReviewIsolation(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, v := f.state, &f.w.transfers
		c, h, dv := &s.transfers, &s.transfers.downloads, &v.downloadView
		add := func(origin transferOrigin) *downloadReport {
			r := &downloadReport{origin: origin, total: 2, failed: 1, completed: 1, failures: map[int]downloadFailure{0: {source: "/first"}}}
			h.add(r)
			s.describeTransferSummary()
			return r
		}
		first := add(transferOriginSFTPWorkspace)
		c.open, v.open = true, true
		s.clickTransferCenterFor(v, hitDownloadFailures)
		s.clickTransferCenter(hitDownloadFailures)
		win := f.window(t, 1160, 740, 1)
		defer win.Close()
		first.forget(0)
		first.recordFailure(1, downloadFailure{source: "/second"})
		paintedTexts(s)
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(h.rows, []int{1}) || !slices.Equal(dv.rows, h.rows) {
			t.Fatalf("failure keys main=%v workspace=%v", h.rows, dv.rows)
		}
		s.clickTransferCenter(hitTransfersClose)
		if h.reviewing || !dv.reviewing {
			t.Fatal("closing main failed to clear exactly one review")
		}
		for range maxDownloadReports {
			add(transferOriginMain)
		}
		if !dv.reviewing || dv.selected != first || !slices.Contains(h.reports, first) {
			t.Fatal("trim discarded the report under review in detached window")
		}
		s.clickTransferCenterFor(v, hitDownloadBack)
		latest := add(transferOriginSFTPWorkspace)
		if dv.selected != latest || h.selected != latest {
			t.Fatal("new batch failed to become current")
		}
		s.clickTransferCenterFor(v, hitTransfersWindowScope.At(int(transferScopeAll)))
		main := add(transferOriginMain)
		if dv.selected != main {
			t.Fatal("All did not follow latest main batch")
		}
		s.clickTransferCenterFor(v, hitDownloadFailures)
		v.expandedFolder, v.details.pinned = 12, 12
		s.clickTransferCenterFor(v, hitTransfersWindowScope.At(int(transferScopeCurrentWindow)))
		if v.expandedFolder != 0 || v.details.pinned != 0 {
			t.Fatal("switch retained out-of-scope row state")
		}
		if dv.selected != latest || dv.reviewing || len(dv.rows) != 0 {
			t.Fatal("switch retained out-of-scope failure review")
		}
	})
}

func TestDetachedSFTPConflictTargetsOnlyPresentedFile(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, w := f.state, f.w
		left := w.openRemoteTabFromSession(0, f.session, false)
		waitSFTPWorkspace(t, s, func() bool { return left.ready() && !left.view.busy })
		c := &s.transfers
		c.open, c.filter, c.details.pinned = true, transferFilterPending, 77
		w.transfers.filter = transferFilterPending
		queue := func(tab *sftpPaneTab, dir, name string) {
			file := filepath.Join(f.dir, name)
			if err := os.WriteFile(file, []byte("replacement"), 0600); err != nil {
				t.Fatal(err)
			}
			if s.queueSFTPUploadTo(tab.view, file, false, dir) == 0 {
				t.Fatal("upload failed")
			}
			waitSFTPWorkspace(t, s, func() bool { return s.transferConflictShowing(tab.view) })
		}
		// Show the right-hand prompt before the earlier tab gets a conflict.
		queue(f.remote, "/home/test", "notes.txt")
		win := f.window(t, 1160, 740, 1)
		defer win.Close()
		queue(left, "/home/test/docs", "guide.md")
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		buttons := 0
		for _, hit := range win.Driver().Snapshot().Hits {
			if hit.ID == hitTransferConflictReplace && !hit.IsLabel {
				buttons++
			}
		}
		if buttons != 1 || w.presentedConflict.owner != f.remote.view {
			t.Fatalf("expected one stable prompt, got %d buttons", buttons)
		}
		clickPaintedHit(t, win.Driver(), hitTransferConflictReplace)
		waitSFTPWorkspace(t, s, func() bool { return c.active == 0 })
		f.server.mu.Lock()
		notes, guide := string(f.server.files["/home/test/notes.txt"]), string(f.server.files["/home/test/docs/guide.md"])
		f.server.mu.Unlock()
		if notes != "replacement" || guide != "guide\n" || !s.transferConflictShowing(left.view) {
			t.Fatalf("wrong replacement: notes=%q guide=%q", notes, guide)
		}
		if c.details.pinned != 77 || c.filter != transferFilterPending {
			t.Fatal("automatic conflict disturbed main window")
		}
		if w.transfers.filter != transferFilterAll {
			t.Fatalf("resolving detached conflict kept detached filter %d, want All", w.transfers.filter)
		}
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := win.Keys("escape"); err != nil {
			t.Fatal(err)
		}
		if s.transferConflictShowing(left.view) || !w.transfers.open {
			t.Fatalf("after Escape: conflict=%v center=%v presented=%v", s.transferConflictShowing(left.view), w.transfers.open, w.presentedConflict.owner == left.view)
		}
	})
}

func TestDetachedSFTPTransferCenterInputIsolation(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, v := f.state, &f.w.transfers
		queueWheelTransfers(s, 40)
		win := f.window(t, 1160, 740, 1)
		defer win.Close()
		driver := win.Driver()
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		hover := func() {
			must(win.Move(v.anchor.X+5, v.anchor.Y+5))
			must(win.Advance(transferHoverOpenDelay + time.Millisecond))
			if !v.hoverOpen {
				t.Fatal("hover preview not opened")
			}
		}
		hover()
		must(win.Move(v.surface.X+15, v.surface.Y+20))
		must(win.Advance(450 * time.Millisecond))
		if !v.hoverOpen {
			t.Fatal("crossing into preview dismissed it")
		}
		must(win.Move(10, 700))
		must(win.Advance(350 * time.Millisecond))
		if v.hoverOpen {
			t.Fatal("preview needs another pointer event to close")
		}
		hover()
		must(win.Keys("escape"))
		must(win.Advance(600 * time.Millisecond))
		if v.hoverOpen {
			t.Fatal("Esc reopened preview under resting pointer")
		}
		must(win.Move(10, 700))
		hover()
		must(driver.DeactivateWindow())
		if v.hoverOpen || !v.hoverTarget.IsZero() {
			t.Fatal("inactive window kept hover")
		}
		must(driver.ActivateWindow())
		clickPaintedHit(t, driver, hitSFTPDetachedTransfers)
		clickPaintedHit(t, driver, hitTransfersWindowScope.At(int(transferScopeAll)))
		// A notice can open while a file is being renamed. Even when
		// click-away commits are enabled a press in the panel is isolated.
		s.sftpRenameOnClick = true
		draft := &sftpInlineRename{directory: f.remote.folder().path, original: "notes.txt"}
		draft.editor.Insert(draft.original)
		f.remote.view.rename = draft
		f.w.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitTransfersSearch})
		if f.remote.view.rename != draft || f.w.textInput(app.TextInputContext{ID: hitSFTPInlineRename}) != nil {
			t.Fatal("transfer search reached the underlying rename editor")
		}
		f.remote.view.rename = nil
		clickPaintedHit(t, driver, hitTransfersSearch)
		must(win.Type("csv"))
		must(win.Keys("enter"))
		must(win.Frame())
		if driver.Snapshot().Focused != hitTransfersList {
			t.Fatal("Enter in search did not focus transfer list")
		}
		must(driver.Key(gfx.KeyPageDown, 0))
		must(win.Frame())
		if v.scroll == 0 || s.transfers.scroll != 0 {
			t.Fatal("PageDown did not move just the detached list")
		}
		x, y := v.list.X+v.list.Width-110, v.list.Y+75
		if !pointInRect(x, y, f.w.ui.list[1]) {
			t.Fatal("test drop must overlap the remote pane")
		}
		for _, phase := range []gfx.FileDropPhase{gfx.FileDropOver, gfx.FileDropDrop} {
			accepted, err := driver.Drop(gfx.FileDropEvent{Phase: phase, X: x, Y: y, Paths: []string{filepath.Join(f.dir, "local.yml")}})
			must(err)
			if accepted || len(s.transfers.entries) != 40 || f.w.drag.active {
				t.Fatal("file drop traversed transfer overlay")
			}
		}
		must(win.Click(52, 560))
		if v.open || !s.transfers.open {
			t.Fatal("outside press did not dismiss just the detached window")
		}
	})
}

func TestDetachedSFTPTransferCenterDockAndResize(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, w := f.state, f.w
		queueWheelTransfers(s, 110)
		for i := range s.transfers.entries {
			e := &s.transfers.entries[i]
			e.origin = transferOriginSFTPWorkspace
			e.snapshot.State = sftpclient.TransferRunning
			e.snapshot.BytesDone, e.snapshot.BytesTotal = 300, 1000
		}
		s.transfers.downloads.add(&downloadReport{origin: transferOriginSFTPWorkspace, total: 2, failed: 1})
		v := &w.transfers
		v.open = true
		win := f.window(t, 640, 420, 2)
		defer win.Close()
		for _, lang := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
			s.setLanguage(lang)
			s.rebuildTransferCenter()
			if err := win.Frame(); err != nil {
				t.Fatal(err)
			}
			if v.badge != "99+" || v.list.Height < 2*transferRowHeight || v.anchor.X+v.anchor.Width > 640 {
				t.Fatalf("%s: anchor=%v list=%v badge=%q", lang, v.anchor, v.list, v.badge)
			}
			cancel := paintedHit(t, win.Driver(), hitTransfersCancelAll)
			if !rectContains(v.surface, cancel.Bounds) {
				t.Fatalf("%s: cancel action outside surface: %v", lang, cancel.Bounds)
			}
		}
		v.compact = true
		if err := win.Resize(1260, 740); err != nil {
			t.Fatal(err)
		}
		if delta := v.anchor.X + v.anchor.Width - v.surface.X - v.surface.Width; delta < -3 || delta > 3 {
			t.Fatalf("card did not follow anchor on resize: %v vs %v", v.surface, v.anchor)
		}
		s.transfers.filter, s.transfers.scroll = transferFilterFailed, 92
		s.clickTransferCenter(hitDownloadFailures)
		v.filter, v.windowScope = transferFilterEnded, transferScopeAll
		v.search.SetText("old")
		s.updateTransferSearchFor(v)
		s.dockSFTPWorkspaceToMain(true)
		if s.transfers.compact || s.transfers.filter != transferFilterFailed || s.transfers.scroll != 92 || !s.transfers.downloads.reviewing {
			t.Fatal("dock replaced the open main view")
		}
		if !s.detachSFTPWorkspaceAt(nil) || v.windowScope != transferScopeCurrentWindow || v.query != "" || v.downloadView.reviewing {
			t.Fatal("new detached host retained stale scope or transient state")
		}
	})
}

func TestDetachedSFTPRevealResultReturnsToOrigin(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, v := f.state, &f.w.transfers
		path := filepath.Join(f.dir, "missing.csv")
		s.transfers.entries = []transferEntry{{id: 1, origin: transferOriginSFTPWorkspace,
			snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted, Destination: path}}}
		s.options.RevealPath = func(string) error { return os.ErrNotExist }
		v.open, v.compact = true, true
		s.rebuildTransferCenter()
		win := f.window(t, 1160, 740, 1)
		defer win.Close()
		id := hitTransfersReveal.At(1)
		clickPaintedHit(t, win.Driver(), id)
		waitSFTPWorkspace(t, s, func() bool { return !s.revealBusy && len(f.w.notices.items) > 0 })
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if f.w.notices.items[0].detail != s.messages.Transfers.ShowInFolderMissing || len(s.fileNotices.items) > 0 || paintedHit(t, win.Driver(), id).Disabled {
			t.Fatal("reveal result did not restore the button and notify only the detached window")
		}
	})
}

func TestDetachedSFTPRecoveryScope(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, v := f.state, &f.w.transfers
		w := f.remote.view
		c := &s.transfers
		// Two origins can share a connection after reconnect. Capture every
		// recovery policy against identical snapshots on that same worker.
		for _, origin := range []transferOrigin{transferOriginMain, transferOriginSFTPWorkspace} {
			for _, conflict := range []bool{false, true} {
				id := len(c.entries) + 1
				c.entries = append(c.entries, transferEntry{id: id, origin: origin, owner: w, conflict: conflict,
					snapshot: sftpclient.TransferSnapshot{ID: uint64(id), State: sftpclient.TransferFailed, Retryable: true}})
			}
		}
		s.describeTransferSummary()
		for _, policy := range []sftpclient.ExistingPolicy{sftpclient.ExistingFail, sftpclient.ExistingSkip, sftpclient.ExistingReplace, sftpclient.ExistingResume} {
			want := 4
			if policy == sftpclient.ExistingFail {
				want = 3
			}
			batch := s.captureTransferBatchFor(v, policy)
			if len(batch.targets) != 1 || batch.targets[0].entry != want || len(s.captureTransferBatch(policy).targets) != 2 {
				t.Fatalf("policy %v selected wrong entries: %+v", policy, batch.targets)
			}
		}
	})
}

func TestDetachedSFTPBatchPrivacyAndLanguage(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, v := f.state, &f.w.transfers
		s.setLanguage(i18n.English)
		h := transferHostFor(&Session{Title: "deploy", Address: "private.example:22"})
		v.host = h
		v.batch = transferBatch{targets: []transferTarget{{entry: 42}}, host: h, detached: true, policy: sftpclient.ExistingReplace}
		s.describeTransferView(v)
		before := v.batch.title
		if !strings.Contains(v.batch.description, h.address) {
			t.Fatal("batch fixture missing host")
		}
		s.hostPrivacy = hostPrivacyState{enabled: true, maskAddress: true}
		if label := s.transferHostLabel(newTransferHost("private.example", h.address)); strings.Contains(label, "private.example") {
			t.Fatalf("address-derived name leaked: %s", label)
		}
		s.setLanguage(i18n.Russian)
		if strings.Contains(v.hostLabel+v.scopeLabel+v.batch.description, h.address) || v.batch.title == before || v.batch.targets[0].entry != 42 {
			t.Fatalf("unsafe or stale confirmation: %+v", v.batch)
		}
	})
}

func TestDetachedSFTPCloseConfirmCancelPreservesTransferCenter(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		w := f.w
		w.transfers.open = true
		w.transfers.compact = false
		w.transfers.hoverOpen = true
		allowed := false
		w.requestDetachedClose(func() { allowed = true })
		if allowed || !w.closeConfirm {
			t.Fatalf("expected close confirmation dialog: allowed=%t confirm=%t", allowed, w.closeConfirm)
		}
		if w.transfers.hoverOpen {
			t.Fatal("close confirmation did not dismiss hover preview")
		}
		if !w.transfers.open {
			t.Fatal("requesting close confirmation closed the open transfer center prematurely")
		}
		w.click(hitSFTPWindowCloseCancel)
		if w.closeConfirm || !w.transfers.open {
			t.Fatalf("canceling close confirmation lost open transfer center: confirm=%t open=%t", w.closeConfirm, w.transfers.open)
		}
		w.requestDetachedClose(func() { allowed = true })
		w.click(hitSFTPWindowCloseConfirm)
		if !allowed || w.transfers.open {
			t.Fatalf("confirming close did not close transfer center: allowed=%t open=%t", allowed, w.transfers.open)
		}
	})
}

type lateDownloadConflictRemote struct {
	*workbenchSFTPRemote
	once      bool
	localPath string
	payload   []byte
}

func (remote *lateDownloadConflictRemote) Stat(remotePath string) (os.FileInfo, error) {
	if !remote.once && remote.localPath != "" {
		remote.once = true
		_ = os.WriteFile(remote.localPath, remote.payload, 0o600)
	}
	return remote.workbenchSFTPRemote.Stat(remotePath)
}

func (remote *lateDownloadConflictRemote) Lstat(remotePath string) (os.FileInfo, error) {
	if !remote.once && remote.localPath != "" {
		remote.once = true
		_ = os.WriteFile(remote.localPath, remote.payload, 0o600)
	}
	return remote.workbenchSFTPRemote.Lstat(remotePath)
}

// Hold the source worker until after the destination's preflight check. Each
// source has its own ID space, so two pastes can have the same task ID.
func queueLatePaste(t *testing.T, dst *State, local, source *sftpView, server *workbenchSFTPRemote, dir string, wait <-chan struct{}) string {
	t.Helper()
	target := filepath.Join(dir, "notes.txt")
	remote := &lateDownloadConflictRemote{workbenchSFTPRemote: server, localPath: target, payload: []byte("original")}
	source.worker.Close()
	source.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) {
		if wait != nil {
			<-wait
		}
		return remote, nil
	}, nil)
	clip := sftpClipboard{view: source, sourceDir: "/home/test", entries: []sftpclient.Entry{{Name: "notes.txt"}}}
	if !dst.pasteRemoteClipboardToLocal(local, clip, dir) {
		t.Fatal("paste rejected")
	}
	return target
}

func TestDetachedSFTPMainConflictOutOfOrder(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s := f.state
		a := f.w.openRemoteTabFromSession(0, f.session, false)
		waitSFTPWorkspace(t, s, func() bool { return a.ready() && !a.view.busy })
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		first := queueLatePaste(t, s, f.session.files, a.view, f.server, t.TempDir(), release)
		second := queueLatePaste(t, s, f.session.files, f.remote.view, f.server, t.TempDir(), nil)
		waitSFTPWorkspace(t, s, func() bool { return s.transferConflictView() == f.remote.view })
		if canvas, _ := paintedTexts(s); !hasHit(canvas, hitTransferConflictReplace) {
			t.Fatal("missing Replace button for B")
		}
		unblock()
		waitSFTPWorkspace(t, s, func() bool { return s.transferConflictShowing(a.view) })
		s.Click(hitTransferConflictReplace)
		waitSFTPWorkspace(t, s, func() bool { return s.transfers.active == 0 })
		check := func() {
			t.Helper()
			one, errA := os.ReadFile(first)
			two, errB := os.ReadFile(second)
			if errA != nil || errB != nil || string(one) != "original" || string(two) != "hello world" || !s.transferConflictShowing(a.view) {
				t.Fatalf("Replace for B changed the wrong file: A=%q (%v), B=%q (%v)", one, errA, two, errB)
			}
		}
		check()
		// Neither a repeated click nor a key aimed at B may answer unpainted A.
		s.Click(hitTransferConflictReplace)
		s.transferCenterKey(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitTransferConflictReplace})
		s.transferCenterKey(gfx.KeyEvent{Key: gfx.KeyEscape})
		check()
		paintedTexts(s)
		// A second failure can reuse the owner, worker and ID. The first
		// attempt's button still must not authorize a retry of the second.
		old := s.transfers.presentedConflict
		if old.owner != a.view || !old.worker.Retry(old.id, sftpclient.ExistingFail) {
			t.Fatal("could not retry A without overwriting")
		}
		waitSFTPWorkspace(t, s, func() bool {
			return s.transferConflictShowing(a.view) && a.view.conflictPrompt.targets[0].attempt != old.attempt
		})
		s.transferCenterKey(gfx.KeyEvent{Key: gfx.KeySpace, Target: hitTransferConflictReplace})
		s.Click(hitTransferConflictReplace)
		check()
		paintedTexts(s)
		s.transferCenterKey(gfx.KeyEvent{Key: gfx.KeyEscape})
		if s.transferConflictShowing(a.view) {
			t.Fatal("Escape did not dismiss A after it was presented")
		}
	})
}

func TestDetachedSFTPGroupedClipboardDestination(t *testing.T) {
	withRemoteWindowApplication(t, func(a *app.Application, _ *remoteWindowHost) {
		src, _, wa, _, remote, server, _ := openSFTPWorkspaceFixture(t)
		dst, _, wb, local, _, _, dir := openSFTPWorkspaceFixture(t)
		group := NewGroup()
		for _, s := range []*State{src, dst} {
			s.options.Group = group
			group.join(s)
			useTestApplication(s, a)
			if !s.detachSFTPWorkspaceAt(nil) {
				t.Fatal("could not detach workspace")
			}
		}
		win := (detachedTransferFixture{w: wb}).window(t, 1160, 740, 1)
		defer win.Close()
		wa.transfers.filter, wb.transfers.filter = transferFilterPending, transferFilterPending
		wa.transfers.details.pinned = 99
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		target := queueLatePaste(t, dst, local.view, remote.view, server, dir, release)
		if src.transfers.open || dst.transfers.open || wa.transfers.open || !wb.transfers.open || !wb.transfers.compact {
			t.Fatal("only the receiving detached window should open its progress card")
		}
		if wb.transfers.scopeActive != 1 || src.transfers.active != 0 || len(wb.transfers.compactRows) != 1 {
			t.Fatal("the download must be visible in B and counted exactly once")
		}
		unblock()
		waitSFTPWorkspace(t, src, func() bool { return wb.windowTransferConflict() == remote.view })
		if wa.windowTransferConflict() != nil || src.transferConflictView() != nil || dst.transferConflictView() != nil {
			t.Fatal("another window can present the destination's conflict")
		}
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if wb.transfers.scopePending != 1 || wa.transfers.scopePending != 0 || wb.presentedConflict.worker != remote.view.worker {
			t.Fatal("the receiving pane must show the pending download and target the source worker")
		}
		if wa.transfers.details.pinned != 99 {
			t.Fatal("B's conflict dismissed A's details")
		}
		// The very same worker can have an unrelated conflict in A.
		upload := filepath.Join(t.TempDir(), "notes.txt")
		if err := os.WriteFile(upload, []byte("unrelated"), 0600); err != nil {
			t.Fatal(err)
		}
		if src.queueSFTPUploadTo(remote.view, upload, false, "/home/test") == 0 {
			t.Fatal("source upload failed")
		}
		waitSFTPWorkspace(t, src, func() bool { return wa.windowTransferConflict() == remote.view })
		wa.transfers.details.pinned = 99
		clickPaintedHit(t, win.Driver(), hitTransferConflictReplace)
		waitSFTPWorkspace(t, src, func() bool { return dst.transfers.completed == 1 })
		if got, err := os.ReadFile(target); err != nil || string(got) != "hello world" {
			t.Fatalf("destination after Replace = %q (%v)", got, err)
		}
		if wa.windowTransferConflict() != remote.view || wa.transfers.details.pinned != 99 ||
			wa.transfers.filter != transferFilterPending || wb.transfers.filter != transferFilterAll {
			t.Fatal("conflict resolution affected the wrong window's controls")
		}
		dst.dismissTransfer(0)
		src.refreshSFTPTransfers(remote.view)
		if len(remote.view.downloadDestinations) != 0 || len(dst.transfers.entries) != 0 || len(src.transfers.entries) != 1 {
			t.Fatal("clearing a routed download leaked its binding or recreated the row in A")
		}
	})
}

func TestDetachedSFTPClipboardLateConflictRouting(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, w := f.state, f.w
		c := &s.transfers
		win := f.window(t, 1160, 740, 1)
		defer win.Close()

		// Direction 1: copy from main sidebar remote, paste to detached local pane.
		// A same-name local file appears after the initial paste check (on worker open).
		detachedDestDir := t.TempDir()
		detachedTarget := filepath.Join(detachedDestDir, "notes.txt")
		mainLate := &lateDownloadConflictRemote{
			workbenchSFTPRemote: f.server,
			localPath:           detachedTarget,
			payload:             []byte("appeared-after-enqueue"),
		}
		f.session.files.worker.Close()
		f.session.files.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return mainLate, nil }, nil)

		c.filter, c.details.pinned = transferFilterPending, 55
		w.transfers.filter = transferFilterPending
		f.local.localRefresh = false
		clipFromMain := sftpClipboard{
			view:      f.session.files,
			sourceDir: "/home/test",
			entries:   []sftpclient.Entry{{Name: "notes.txt"}},
		}
		if !s.pasteRemoteClipboardToLocal(f.local.view, clipFromMain, detachedDestDir) {
			t.Fatal("paste from main sidebar to detached local pane failed")
		}
		if c.open || !w.transfers.open || !w.transfers.compact {
			t.Fatalf("progress routing wrong for main->detached paste: mainOpen=%t detachedOpen=%t compact=%t",
				c.open, w.transfers.open, w.transfers.compact)
		}
		waitSFTPWorkspace(t, s, func() bool {
			return s.transferConflictShowing(f.session.files)
		})
		if c.details.pinned != 55 {
			t.Fatalf("late detached-origin conflict dismissed main window details: pinned=%d", c.details.pinned)
		}
		if s.transferConflictView() != nil {
			t.Fatal("late conflict for main->detached paste routed to main window")
		}
		mainCanvas, _ := paintedTexts(s)
		if hasHit(mainCanvas, hitTransferConflictReplace) {
			t.Fatal("main window painted conflict dialog for detached-origin paste")
		}
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if w.presentedConflict.owner != f.session.files || w.presentedConflict.worker != f.session.files.worker {
			t.Fatalf("detached window did not present main worker's conflict: %+v", w.presentedConflict)
		}
		clickPaintedHit(t, win.Driver(), hitTransferConflictReplace)
		if !f.local.localRefresh {
			t.Fatal("resolving detached-origin download conflict did not schedule detached local tab refresh")
		}
		waitSFTPWorkspace(t, s, func() bool {
			return c.active == 0 && !s.transferConflictShowing(f.session.files)
		})
		got, err := os.ReadFile(detachedTarget)
		if err != nil || string(got) != "hello world" {
			t.Fatalf("detached target after Replace = %q (err=%v), want %q", string(got), err, "hello world")
		}
		if w.transfers.filter != transferFilterAll {
			t.Fatalf("detached filter after resolving own conflict = %d, want All", w.transfers.filter)
		}
		if c.filter != transferFilterPending {
			t.Fatalf("resolving detached-origin conflict disturbed main window filter=%d", c.filter)
		}

		// Direction 2: copy from detached remote pane, paste to main sidebar local view.
		w.transfers.close()
		c.close()
		mainDestDir := t.TempDir()
		mainTarget := filepath.Join(mainDestDir, "notes.txt")
		detachedLate := &lateDownloadConflictRemote{
			workbenchSFTPRemote: f.server,
			localPath:           mainTarget,
			payload:             []byte("appeared-after-enqueue"),
		}
		f.remote.view.worker.Close()
		f.remote.view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return detachedLate, nil }, nil)

		c.filter = transferFilterPending
		w.transfers.filter, w.transfers.details.pinned = transferFilterPending, 66
		clipFromDetached := sftpClipboard{
			view:      f.remote.view,
			sourceDir: "/home/test",
			entries:   []sftpclient.Entry{{Name: "notes.txt"}},
		}
		if !s.pasteRemoteClipboardToLocal(f.session.files, clipFromDetached, mainDestDir) {
			t.Fatal("paste from detached remote pane to main local view failed")
		}
		if !c.open || !c.compact || w.transfers.open {
			t.Fatalf("progress routing wrong for detached->main paste: mainOpen=%t compact=%t detachedOpen=%t",
				c.open, c.compact, w.transfers.open)
		}
		waitSFTPWorkspace(t, s, func() bool {
			return s.transferConflictShowing(f.remote.view)
		})
		if w.transfers.details.pinned != 66 {
			t.Fatalf("late main-origin conflict dismissed detached window details: pinned=%d", w.transfers.details.pinned)
		}
		if w.windowTransferConflict() != nil {
			t.Fatal("late conflict for detached->main paste routed to detached window")
		}
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		for _, hit := range win.Driver().Snapshot().Hits {
			if hit.ID == hitTransferConflictReplace {
				t.Fatal("detached window painted conflict dialog for main-origin paste")
			}
		}
		if s.transferConflictView() != f.remote.view {
			t.Fatalf("main window transferConflictView = %v, want detached source worker view", s.transferConflictView())
		}
		mainCanvas, _ = paintedTexts(s)
		if !hasHit(mainCanvas, hitTransferConflictReplace) {
			t.Fatal("main window did not paint conflict dialog for main-origin paste")
		}
		// Docking while a main-origin conflict is live on a workspace tab must
		// keep the conflict modal over the docked workspace and yield to workspace dialogs.
		s.dockSFTPWorkspaceToMain(true)
		if !w.transferConflictOpen() {
			t.Fatal("docked workspace did not treat active main-origin conflict as modal")
		}
		w.fileProperties.open = true
		if s.transferConflictAllowed(f.remote.view) {
			t.Fatal("main-origin conflict was allowed over docked workspace file properties dialog")
		}
		w.fileProperties.open = false
		if !s.detachSFTPWorkspaceAt(nil) {
			t.Fatal("failed to re-detach workspace")
		}
		if !s.clickTransferCenter(hitTransferConflictReplace) {
			t.Fatal("main window failed to handle conflict Replace click")
		}
		waitSFTPWorkspace(t, s, func() bool {
			return c.active == 0 && !s.transferConflictShowing(f.remote.view)
		})
		got, err = os.ReadFile(mainTarget)
		if err != nil || string(got) != "hello world" {
			t.Fatalf("main target after Replace = %q (err=%v), want %q", string(got), err, "hello world")
		}
		if c.filter != transferFilterAll {
			t.Fatalf("main filter after resolving own conflict = %d, want All", c.filter)
		}
		if w.transfers.filter != transferFilterPending {
			t.Fatalf("resolving main-origin conflict disturbed detached window filter=%d", w.transfers.filter)
		}
	})
}

func TestDockedSFTPWorkspaceConflictKeyboardAndTextInput(t *testing.T) {
	withDetachedTransfers(t, func(f detachedTransferFixture) {
		s, w := f.state, f.w
		s.dockSFTPWorkspaceToMain(true)

		// Queue a workspace conflict while the workspace is docked so the main
		// page owns and paints the conflict dialog over the active SFTP tab.
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		target := queueLatePaste(t, s, f.local.view, f.remote.view, f.server, f.dir, release)
		unblock()
		waitSFTPWorkspace(t, s, func() bool { return s.transferConflictView() == f.remote.view })

		mainCanvas, _ := paintedTexts(s)
		if !hasHit(mainCanvas, hitTransferConflictReplace) {
			t.Fatal("main window did not paint conflict dialog over docked SFTP tab")
		}
		if s.presentedTransferConflict() != f.remote.view {
			t.Fatal("main window did not publish presentedConflict for docked workspace")
		}
		// Text input targeting the docked workspace must stay blocked while the
		// main-hosted conflict dialog is presented.
		if input := w.textInput(app.TextInputContext{ID: sftpWindowPath[0]}); input != nil {
			t.Fatal("docked workspace exposed text input while main-hosted conflict dialog was presented")
		}
		// Escape routed through State.Key -> sftpTabKey -> w.key must dismiss the dialog.
		escRes := s.Key(gfx.KeyEvent{Key: gfx.KeyEscape})
		if !escRes.Handled || s.transferConflictShowing(f.remote.view) {
			t.Fatalf("Escape did not dismiss docked conflict dialog: handled=%t showing=%t", escRes.Handled, s.transferConflictShowing(f.remote.view))
		}

		// Re-show conflict and confirm Enter on focused Replace resolves it.
		s.showTransferConflict(f.remote.view)
		mainCanvas, _ = paintedTexts(s)
		if !hasHit(mainCanvas, hitTransferConflictReplace) {
			t.Fatal("re-shown conflict dialog not painted")
		}
		enterRes := s.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitTransferConflictReplace})
		if !enterRes.Handled {
			t.Fatal("Enter on focused Replace button was not handled for docked conflict dialog")
		}
		waitSFTPWorkspace(t, s, func() bool {
			return s.transfers.completed == 1 && !s.transferConflictShowing(f.remote.view)
		})
		if got, err := os.ReadFile(target); err != nil || string(got) != "hello world" {
			t.Fatalf("target after keyboard Replace = %q (err=%v), want %q", got, err, "hello world")
		}
	})
}

func TestDetachedSFTPRoutedDownloadResumesAfterWorkerReplacement(t *testing.T) {
	withRemoteWindowApplication(t, func(a *app.Application, _ *remoteWindowHost) {
		src, _, _, _, remote, server, _ := openSFTPWorkspaceFixture(t)
		dst, _, wb, local, _, _, dir := openSFTPWorkspaceFixture(t)
		group := NewGroup()
		for _, s := range []*State{src, dst} {
			s.options.Group = group
			group.join(s)
			useTestApplication(s, a)
			if !s.detachSFTPWorkspaceAt(nil) {
				t.Fatal("could not detach workspace")
			}
		}

		// Start a gated download routed from window A (src) into window B (dst).
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		remote.view.worker.Close()
		remote.view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) {
			<-release
			return nil, os.ErrClosed
		}, nil)
		_ = server
		target := filepath.Join(dir, "resumed-notes.txt")
		req := sftpDownloadRequest{
			view:      remote.view,
			remoteDir: "/home/test",
			entry:     sftpclient.Entry{Name: "notes.txt", Size: 11},
			localPath: target,
			policy:    sftpclient.ExistingReplace,
		}
		if queued := dst.startSFTPDownloads(local.view, []sftpDownloadRequest{req}); queued != 1 {
			t.Fatalf("queued = %d, want 1", queued)
		}
		if len(dst.transfers.entries) != 1 || len(src.transfers.entries) != 0 {
			t.Fatalf("routed download stores: dst=%d src=%d, want dst=1 src=0", len(dst.transfers.entries), len(src.transfers.entries))
		}

		// Interrupt, close, and archive the source worker as happens on disconnect / sudo toggle.
		oldWorker := remote.view.worker
		oldWorker.Interrupt()
		unblock()
		waitSFTPWorkspace(t, src, func() bool {
			src.refreshSFTPTransfers(remote.view)
			return len(dst.transfers.entries) == 1 && dst.transfers.entries[0].snapshot.State == sftpclient.TransferInterrupted
		})
		oldWorker.Close()
		src.archiveTransfers(remote.view)
		if dst.transfers.entries[0].owner != nil || dst.transfers.interrupted != 1 {
			t.Fatalf("archived routed download state: owner=%v interrupted=%d", dst.transfers.entries[0].owner, dst.transfers.interrupted)
		}
		if len(remote.view.downloadDestinations) != 0 {
			t.Fatal("archiveTransfers did not clear downloadDestinations")
		}

		// Attach a replacement worker on window A for the same host and resume.
		replacement := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return testSFTPRemote(), nil }, nil)
		defer replacement.Close()
		remote.view.worker = replacement
		src.resumeInterruptedTransfers(remote.view)

		if dst.transfers.entries[0].owner != remote.view {
			t.Fatal("replacement worker in window A did not resume routed interrupted download in window B")
		}
		if remote.view.downloadDestinations[dst] == nil {
			t.Fatal("resumed routed download did not rebind downloadDestinations")
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			src.Wake()
			src.refreshSFTPTransfers(remote.view)
			if dst.transfers.completed == 1 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if dst.transfers.completed != 1 {
			t.Fatalf("routed resume did not complete: completed=%d entry=%+v workerTransfers=%+v dests=%+v",
				dst.transfers.completed, dst.transfers.entries[0].snapshot, remote.view.transfers, remote.view.downloadDestinations)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != "hello world" {
			t.Fatalf("resumed routed download content = %q (err=%v), want %q", got, err, "hello world")
		}
		if wb.transfers.scopeEnded != 1 {
			t.Fatalf("window B detached scopeEnded = %d, want 1", wb.transfers.scopeEnded)
		}
	})
}
