package workbench

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

// The first source has disappeared since the directory was listed. Even if
// all the other downloads succeed it must still be possible to find and retry it.
func TestDownloadBatchEarlyFailure(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	v := session.files
	dir := t.TempDir()
	requests := make([]sftpDownloadRequest, maxTransferHistory+1)
	remote.mu.Lock()
	for i := range requests {
		name := fmt.Sprintf("report-%03d", i)
		if i != 0 {
			remote.entries[v.path] = append(remote.entries[v.path], workbenchFileInfo{name: name, size: 1, mode: 0644})
			remote.files[v.path+"/"+name] = []byte("x")
		}
		requests[i] = sftpDownloadRequest{view: v, remoteDir: v.path, entry: sftpclient.Entry{Name: name}, localPath: filepath.Join(dir, name)}
	}
	remote.mu.Unlock()
	if n := state.queueSFTPDownloads(v, requests); n != len(requests) {
		t.Fatalf("queued %d of %d", n, len(requests))
	}
	c := &state.transfers
	waitSFTP(t, state, session, func(*sftpView) bool { return c.active == 0 && c.ended > 0 })
	list, err := os.ReadDir(dir)
	if err != nil || len(list) != len(requests)-1 {
		t.Fatalf("downloaded %d items: %v", len(list), err)
	}
	if c.failed != 1 || c.retryCount != 1 || len(c.entries) != maxTransferHistory {
		t.Fatalf("history: %d entries, %d failed, %d retryable", len(c.entries), c.failed, c.retryCount)
	}
	if !c.historyTrimmed || len(c.downloads.reports) != 1 {
		t.Fatal("missing download report or history notice")
	}
	report := c.downloads.selected
	if report.total != len(requests) || report.completed != len(list) || report.failed != 1 || report.failures[0].destination != requests[0].localPath || report.failures[0].reason == "" {
		t.Fatalf("incorrect report: %+v", report)
	}
	c.filter = transferFilterEnded
	c.search.SetText("unrelated")
	state.updateTransferSearch()
	state.describeTransferSummary()
	state.clickTransferCenter(hitTransfersExpand)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	limit := fmt.Sprintf(state.messages.Transfers.HistoryLimitFmt, maxTransferHistory)
	if !containsCanvasText(&canvas, state.downloadSummary(report)) || !containsCanvasText(&canvas, limit) {
		t.Fatal("batch totals and history notice must be visible outside the filtered list")
	}
	state.clickTransferCenter(hitDownloadFailures)
	var failures gfx.Canvas
	state.Paint(&failures, gfx.Size{Width: 1280, Height: 800})
	f := report.failures[0]
	if !containsCanvasText(&failures, path.Base(f.source)) ||
		!containsCanvasText(&failures, state.messages.Transfers.RemotePath+"  "+path.Dir(f.source)) ||
		!containsCanvasText(&failures, state.messages.Transfers.LocalPath+"  "+dir) ||
		containsCanvasText(&failures, limit) {
		t.Fatal("expected filename and both directories outside the history view")
	}
	if hit, ok := hitByID(&failures, hitDownloadFailure.At(0)); !ok || hit.Label != f.source+" → "+f.destination+"\n"+f.reason {
		t.Fatal("missing full paths or original error in the failure details")
	}
	retry := hitTransfersRetry.At(c.entries[0].id)
	if _, ok := hitByID(&failures, retry); !ok {
		t.Fatal("cannot retry the failed item from the report")
	}
	remote.mu.Lock()
	name := requests[0].entry.Name
	remote.entries[v.path] = append(remote.entries[v.path], workbenchFileInfo{name: name, size: 1, mode: 0644})
	remote.files[v.path+"/"+name] = []byte("x")
	remote.mu.Unlock()
	state.clickTransferCenter(retry)
	waitSFTP(t, state, session, func(*sftpView) bool { return report.completed == len(requests) })
	if report.total != len(requests) || report.failed != 0 || len(report.failures) != 0 {
		t.Fatalf("retry counted twice: %+v", report)
	}
	state.clickTransferCenter(hitDownloadBack)
	if c.filter != transferFilterEnded || c.query != "unrelated" {
		t.Fatal("reviewing failures changed history filters")
	}
}

func TestDownloadBatchHistoryOverflow(t *testing.T) {
	for _, failures := range []int{0, 3, 5849} {
		t.Run(fmt.Sprint(failures), func(t *testing.T) {
			state := newTestState(t, Options{})
			c := &state.transfers
			r := &downloadReport{total: 5849}
			c.downloads.add(r)
			for i := range r.total {
				e := transferEntry{id: i + 1, download: downloadItem{report: r, index: i}, snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted}}
				if i < failures {
					e.snapshot.State = sftpclient.TransferFailed
					e.snapshot.Source = fmt.Sprintf("/in/%d", i)
					e.snapshot.Error = "permission denied"
				}
				e.download.update(e.snapshot, false)
				c.entries = append(c.entries, e)
			}
			state.trimTransferHistory()
			state.describeTransferSummary()
			if r.failed != failures || len(r.failures) != failures || r.completed != 5849-failures || c.failed != min(failures, maxTransferHistory) || len(c.entries) != maxTransferHistory {
				t.Fatalf("report %d complete, %d failures (%d details), history %d failed of %d", r.completed, r.failed, len(r.failures), c.failed, len(c.entries))
			}
			if failures > maxTransferHistory {
				state.clickTransferCenter(hitTransfersExpand)
				state.clickTransferCenter(hitDownloadFailures)
				var canvas gfx.Canvas
				state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
				if !containsCanvasText(&canvas, "0") || !containsCanvasText(&canvas, state.messages.SFTPErrPermissionDenied) {
					t.Fatal("trimmed failure missing from report")
				}
				state.clickTransferCenter(hitDownloadBack)
			}
			state.clickTransferCenter(hitTransfersClear)
			if c.downloads.selected != nil || c.historyTrimmed || len(c.entries) != 0 {
				t.Fatal("clear history left download data behind")
			}
		})
	}
}

func TestDownloadBatchFailureDetails(t *testing.T) {
	state := newTestState(t, Options{})
	const denied = `sftp: "permission denied" (SSH_FX_FAILURE)`
	const other = `sftp: "disk full" (SSH_FX_FAILURE)`
	for _, reason := range []string{denied, `sftp: "Access denied" (SSH_FX_PERMISSION_DENIED)`, "open /tmp/a: permission denied"} {
		if got := state.sftpErrorText(reason); got != state.messages.SFTPErrPermissionDenied {
			t.Errorf("permission error not localized: %q", got)
		}
	}
	target := filepath.Join("Downloads", "invoice (1).pdf")
	r := &downloadReport{total: 2, failed: 2, failures: map[int]downloadFailure{
		0: {source: "/in/invoice.pdf", destination: target, reason: denied},
		1: {source: "/in/other.pdf", destination: "other.pdf", reason: other},
	}}
	state.transfers.downloads.add(r)
	state.clickTransferCenter(hitTransfersExpand)
	state.clickTransferCenter(hitDownloadFailures)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 960, Height: 640})
	for _, want := range []string{"invoice.pdf", state.messages.Transfers.LocalPath + "  " + target, state.messages.SFTPErrPermissionDenied, other} {
		if !containsCanvasText(&canvas, want) {
			t.Errorf("missing failure detail %q", want)
		}
	}
}

func TestDownloadBatchIndependentOfAutoClear(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	v := session.files
	state.sftpClearCompleted = true
	dir := t.TempDir()
	requests := []sftpDownloadRequest{
		{view: v, entry: v.rows[0].entry, remoteDir: v.path, localPath: filepath.Join(dir, "docs")},
		{view: v, entry: v.rows[1].entry, remoteDir: v.path, localPath: filepath.Join(dir, "notes.txt")},
		{entry: sftpclient.Entry{Name: "missing"}, remoteDir: v.path, localPath: filepath.Join(dir, "missing")},
	}
	if n := state.queueSFTPDownloads(v, requests); n != 2 {
		t.Fatalf("queued %d want 2", n)
	}
	c := &state.transfers
	r := c.downloads.selected
	waitSFTP(t, state, session, func(*sftpView) bool { return len(c.entries) == 0 })
	if r == nil || r.total != 3 || r.completed != 2 || r.rejected != 1 || r.failed != 0 || r.failures[2].source != "/home/test/missing" || !c.canClear() {
		t.Fatalf("incorrect auto-cleared report: %+v", r)
	}
}

func TestDownloadBatchRetryAndInterruption(t *testing.T) {
	first, second := &downloadReport{total: 2}, &downloadReport{total: 2}
	a, b := downloadItem{report: first}, downloadItem{report: second}
	s := sftpclient.TransferSnapshot{State: sftpclient.TransferFailed, Error: "not found"}
	a.update(s, true)
	if first.failed != 0 {
		t.Fatal("conflict counted as a failure")
	}
	a.update(s, false)
	b.update(s, false)
	s.Error = "permission denied"
	b.update(s, false)
	if second.failed != 1 || second.failures[0].reason != s.Error {
		t.Fatal("stale error after fast retry")
	}
	s.State, s.Error = sftpclient.TransferInterrupted, "interrupted"
	a.update(s, false)
	if first.failures[0].reason != "not found" {
		t.Fatal("disconnect replaced original failure")
	}
	s.State = sftpclient.TransferCompleted
	a.update(s, false)
	a.update(s, false)
	if first.completed != 1 || first.failed != 0 || second.failed != 1 || len(second.failures) != 1 {
		t.Fatal("retry changed the wrong batch or counted twice")
	}
}

func TestDownloadBatchClearWhileRunning(t *testing.T) {
	state := newTestState(t, Options{})
	c := &state.transfers
	r := &downloadReport{total: 2, failed: 1, failures: map[int]downloadFailure{0: {source: "/first"}}}
	c.downloads.add(r)
	e := transferEntry{id: 1, download: downloadItem{report: r, index: 1}, snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationDownload, State: sftpclient.TransferPaused, Source: "/second"}}
	c.entries = []transferEntry{e, {id: 2, snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferCompleted}}}
	state.rebuildTransferCenter()
	state.clickTransferCenter(hitTransfersExpand)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 960, Height: 640})
	if _, ok := hitByID(&canvas, hitDownloadFailures); !ok {
		t.Fatal("paused work hid the failure list")
	}
	state.clickTransferCenter(hitTransfersClear)
	if len(c.entries) != 1 || c.entries[0].download.report != r || c.downloads.selected != r || c.canClear() {
		t.Fatal("clear detached a running selection")
	}
	c.entries[0].snapshot.State = sftpclient.TransferFailed
	state.rebuildTransferCenter()
	if r.failed != 2 || r.failures[1].source != "/second" {
		t.Fatalf("lost late failure: %+v", r)
	}
}

func TestDownloadBatchRetention(t *testing.T) {
	c := &transferCenter{}
	slow := &downloadReport{total: 2}
	c.downloads.add(slow)
	oldest := &downloadReport{total: 2, completed: 2}
	c.downloads.add(oldest)
	c.entries = []transferEntry{{download: downloadItem{report: oldest}}}
	for i := 1; i < maxDownloadReports; i++ {
		c.downloads.add(&downloadReport{total: 2, completed: 2})
	}
	c.trimDownloadReports()
	if len(c.downloads.reports) != maxDownloadReports+1 {
		t.Fatal("dropped active batch")
	}
	slow.completed = 2
	c.trimDownloadReports()
	if len(c.downloads.reports) != maxDownloadReports || c.entries[0].download.report != nil {
		t.Fatal("expired batch stayed bound or slow batch was evicted on completion")
	}
	for i := 0; i <= maxDownloadFailures; i++ {
		slow.recordFailure(i, downloadFailure{source: "/failed"})
	}
	slow.recordFailure(0, downloadFailure{source: "/new"})
	if len(slow.failures) != maxDownloadFailures || slow.failures[0].source != "/new" {
		t.Fatal("failure limit prevented updating an existing item")
	}
}

func TestDownloadBatchCrossWindowPasteAndMove(t *testing.T) {
	src, session, _, _ := openTestSFTP(t)
	dst := newTestState(t, Options{})
	group := &Group{members: []*State{src, dst}}
	src.options.Group, dst.options.Group = group, group
	defer func() { src.options.Group, dst.options.Group = nil, nil }()
	v := session.files
	clip := sftpClipboard{view: v, sourceDir: v.path, entries: []sftpclient.Entry{{Name: "missing"}, {Name: "notes.txt"}}}
	if !dst.pasteRemoteClipboardToLocal(&sftpView{}, clip, t.TempDir()) {
		t.Fatal("paste rejected")
	}
	waitSFTP(t, src, session, func(*sftpView) bool { return src.transfers.active == 0 })
	r := src.transfers.downloads.selected
	if r == nil || r.failed != 1 || r.completed != 1 || len(dst.transfers.entries) != 0 || dst.transfers.downloads.selected != nil {
		t.Fatal("paste report did not follow the source worker")
	}
	src.clickTransferCenter(hitDownloadFailures)
	moved := src.detachTransfers(v, nil)
	dst.adoptTransfers(moved)
	if src.transfers.downloads.selected != nil || src.transfers.downloads.reviewing || dst.transfers.downloads.selected != r || r.failed != 1 {
		t.Fatal("moving the tab left a shared or double-counted report")
	}
	src.adoptTransfers(dst.detachTransfers(v, nil))
}

func TestDownloadBatchIncludesBrokenLinks(t *testing.T) {
	entries := []sftpclient.Entry{
		{Name: "missing-link", Mode: os.ModeSymlink, LinkBroken: true},
		{Name: "notes.txt"},
	}

	t.Run("preserve default queues and recreates broken link", func(t *testing.T) {
		state, _, w, local, remote, remoteFS, dir := openSFTPWorkspaceFixture(t)
		if state.sftpSymlinkMode != sftpclient.SymlinkPreserve {
			t.Fatalf("default symlink mode = %v, want preserve", state.sftpSymlinkMode)
		}
		if err := remoteFS.Symlink("/home/test/does-not-exist", "/home/test/missing-link"); err != nil {
			t.Fatal(err)
		}
		probeDir := t.TempDir()
		canSymlink := os.Symlink("probe-target", filepath.Join(probeDir, "probe")) == nil

		w.transferBetweenTabs(remote, local, entries, "/home/test", dir)
		r := state.transfers.downloads.selected
		if r == nil || r.total != 2 || r.rejected != 0 {
			t.Fatalf("preserve batch report = %+v, want total=2 rejected=0", r)
		}
		waitSFTPWorkspace(t, state, func() bool { return r.completed+r.failed == 2 })
		if len(remote.view.transfers) != 2 {
			t.Fatalf("worker transfers = %d, want 2", len(remote.view.transfers))
		}
		if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
			t.Fatalf("notes.txt did not transfer: %v", err)
		}
		localLink := filepath.Join(dir, "missing-link")
		if canSymlink {
			if r.completed != 2 || r.failed != 0 {
				t.Fatalf("preserve batch settled = completed:%d failed:%d, want 2/0", r.completed, r.failed)
			}
			info, err := os.Lstat(localLink)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("missing-link should be recreated as a symlink: info=%v err=%v", info, err)
			}
			target, err := os.Readlink(localLink)
			if err != nil || target != "/home/test/does-not-exist" {
				t.Fatalf("missing-link target = %q, %v; want /home/test/does-not-exist", target, err)
			}
		} else {
			if r.completed != 1 || r.failed != 1 {
				t.Fatalf("unprivileged preserve batch settled = completed:%d failed:%d, want 1/1", r.completed, r.failed)
			}
			if !strings.Contains(r.failures[0].reason, sftpclient.ErrSymlinkPrivilege.Error()) {
				t.Fatalf("missing-link failure reason = %q, want %q", r.failures[0].reason, sftpclient.ErrSymlinkPrivilege.Error())
			}
		}
	})

	t.Run("follow rejects broken link before queueing", func(t *testing.T) {
		state, _, w, local, remote, _, dir := openSFTPWorkspaceFixture(t)
		state.sftpSymlinkMode = sftpclient.SymlinkFollow
		state.configureSFTPWorker(remote.view)

		w.transferBetweenTabs(remote, local, entries, "/home/test", dir)
		r := state.transfers.downloads.selected
		if r == nil || r.total != 2 || r.rejected != 1 || r.failures[0].reason != state.messages.Tools.LinkBroken {
			t.Fatalf("broken link missing from selection: %+v", r)
		}
		waitSFTPWorkspace(t, state, func() bool { return r.completed == 1 })
		if r.failed != 0 || len(remote.view.transfers) != 1 {
			t.Fatal("broken link should not enter the worker queue")
		}
		if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
			t.Fatalf("notes.txt did not transfer: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "missing-link")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rejected broken link should not exist locally: %v", err)
		}
	})

	t.Run("skip queues and omits broken link", func(t *testing.T) {
		state, _, w, local, remote, remoteFS, dir := openSFTPWorkspaceFixture(t)
		state.sftpSymlinkMode = sftpclient.SymlinkSkip
		state.configureSFTPWorker(remote.view)
		if err := remoteFS.Symlink("/home/test/does-not-exist", "/home/test/missing-link"); err != nil {
			t.Fatal(err)
		}

		w.transferBetweenTabs(remote, local, entries, "/home/test", dir)
		r := state.transfers.downloads.selected
		if r == nil || r.total != 2 || r.rejected != 0 {
			t.Fatalf("skip batch report = %+v, want total=2 rejected=0", r)
		}
		waitSFTPWorkspace(t, state, func() bool { return r.completed == 2 })
		if r.failed != 0 || len(remote.view.transfers) != 2 {
			t.Fatalf("skip batch settled = completed:%d failed:%d queued:%d, want 2/0/2", r.completed, r.failed, len(remote.view.transfers))
		}
		if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
			t.Fatalf("notes.txt did not transfer: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "missing-link")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("skipped broken link should not exist locally: %v", err)
		}
	})
}
