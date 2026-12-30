package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func openDetachedSFTPWorkspaceHeadless(t *testing.T, state *State, w *sftpWindow, width, height int, scale float64) *headless.Session {
	t.Helper()
	if scale <= 0 {
		scale = 1
	}
	view, err := headless.Open(w.detachedConfig(width, height, nil), nil, headless.Options{Scale: scale})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestDetachedSFTPTransferDockDefaultAndPersistence(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, w, localTab, remoteTab, _, localDir := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)

		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		if w.transferDock.collapsed {
			t.Fatal("bottom transfer dock should default to expanded")
		}

		win := openDetachedSFTPWorkspaceHeadless(t, state, w, 1180, 740, 1)
		if w.transferDock.bounds.Height != sftpTransferDockDefaultHeight {
			t.Fatalf("default dock height = %.1f, want %.1f", w.transferDock.bounds.Height, sftpTransferDockDefaultHeight)
		}
		if _, ok := hitByIDSnapshot(win.Snapshot().Hits, hitSFTPTransferDockSplit); !ok {
			t.Fatal("missing vertical splitter between dual panes and transfer dock")
		}
		if w.transferDock.filterScope.IsZero() {
			t.Fatal("missing status filter dropdown in transfer dock header")
		}
		if _, ok := hitByIDSnapshot(win.Snapshot().Hits, hitTransferCenter); ok {
			t.Fatal("detached window titlebar must not mount the floating transfer center button")
		}

		// Resize dock height, then collapse, and verify persistence round-trip.
		w.transferDock.height = 248
		if !w.clickTransferDock(hitSFTPTransferDockToggle) {
			t.Fatal("toggle click was not handled")
		}
		if !w.transferDock.collapsed {
			t.Fatal("dock did not collapse after toggle")
		}
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if w.transferDock.bounds.Height != sftpTransferDockCollapsedHeight {
			t.Fatalf("collapsed dock height = %.1f, want %.1f", w.transferDock.bounds.Height, sftpTransferDockCollapsedHeight)
		}

		saved := state.savedSFTPWorkspace()
		if saved == nil || saved.TransferDockHeight != 248 || !saved.TransferDockCollapsed {
			t.Fatalf("saved workspace = %+v, want dock height=248 collapsed=true", saved)
		}

		restored := New(Options{})
		restored.restoreSFTPWorkspace(saved)
		if restored.sftpWorkspace == nil {
			t.Fatal("restored sftpWorkspace is nil")
		}
		if restored.sftpWorkspace.transferDock.height != 248 || !restored.sftpWorkspace.transferDock.collapsed {
			t.Fatalf("restored dock state = (height=%.1f collapsed=%t), want (248, true)",
				restored.sftpWorkspace.transferDock.height, restored.sftpWorkspace.transferDock.collapsed)
		}

		// Starting a new transfer while collapsed automatically expands the dock.
		_ = localTab
		uploadPath := filepath.Join(localDir, "local.yml")
		w.queueLocalPathsToTab(remoteTab, []string{uploadPath}, remoteTab.view.path)
		if w.transferDock.collapsed {
			t.Fatal("starting a transfer in detached window should auto-expand a collapsed dock")
		}
	})
}

func TestDetachedSFTPTransferDockSilentMainLoggingAndIsolation(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, session, w, _, remoteTab, _, localDir := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)

		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		state.transfers.close()

		// 1. Transfer initiated in detached dual-pane window:
		//    - enters main window state.transfers history silently
		//    - does NOT wake/open main window transfer center
		//    - appears in detached window bottom dock
		detachedFile := filepath.Join(localDir, "detached-upload.txt")
		if err := os.WriteFile(detachedFile, []byte("from-detached"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.queueLocalPathsToTab(remoteTab, []string{detachedFile}, remoteTab.view.path)
		waitSFTPWorkspace(t, state, func() bool {
			return workspaceTransferCompleted(remoteTab.view, sftpclient.OperationUpload, "/home/test/detached-upload.txt")
		})
		if state.transfers.open {
			t.Fatal("detached dual-pane transfer must not wake main window transfer center")
		}
		if len(state.transfers.entries) == 0 {
			t.Fatal("detached transfer was not logged in main window transfer center store")
		}
		w.collectTransferDockEntries()
		if len(w.transferDock.rows) != 1 {
			t.Fatalf("detached dock rows = %d, want 1", len(w.transferDock.rows))
		}
		if state.transfers.entries[w.transferDock.rows[0].index].originWindow != w {
			t.Fatal("detached transfer entry did not bind originWindow to detached workspace")
		}

		// 2. Transfer initiated in main window side SFTP panel:
		//    - opens main window compact transfer center
		//    - does NOT appear in detached window bottom dock
		mainFile := filepath.Join(localDir, "main-upload.txt")
		if err := os.WriteFile(mainFile, []byte("from-main"), 0o600); err != nil {
			t.Fatal(err)
		}
		state.queueSFTPUploadTo(session.files, mainFile, false, "/home/test")
		waitSFTP(t, state, session, func(view *sftpView) bool {
			return workspaceTransferCompleted(view, sftpclient.OperationUpload, "/home/test/main-upload.txt")
		})
		if !state.transfers.open || !state.transfers.compact {
			t.Fatalf("main window transfer should open compact transfer center, got open=%t compact=%t",
				state.transfers.open, state.transfers.compact)
		}
		w.collectTransferDockEntries()
		if len(w.transferDock.rows) != 1 {
			t.Fatalf("main window transfer leaked into detached dock: rows=%d, want 1", len(w.transferDock.rows))
		}
		if len(state.transfers.entries) != 2 {
			t.Fatalf("main window transfer store entries = %d, want 2 (both logged)", len(state.transfers.entries))
		}

		// 3. Dock back to main window:
		//    - bottom dock is no longer active
		//    - new transfer in docked dual-pane tab resumes opening main transfer center
		state.dockSFTPWorkspaceToMain(true)
		state.transfers.close()
		dockedFile := filepath.Join(localDir, "docked-upload.txt")
		if err := os.WriteFile(dockedFile, []byte("after-dock"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.queueLocalPathsToTab(remoteTab, []string{dockedFile}, remoteTab.view.path)
		if !state.transfers.open || !state.transfers.compact {
			t.Fatalf("docked dual-pane transfer should open main transfer center, got open=%t compact=%t",
				state.transfers.open, state.transfers.compact)
		}
	})
}

func TestDetachedSFTPTransferDockScopedActionsAndStaleTargetGuard(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, session, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}

		now := time.Now()
		state.transfers.entries = []transferEntry{
			{
				id:           1,
				owner:        remoteTab.view,
				originWindow: w,
				title:        "app-release.tar.gz",
				searchTitle:  "app-release.tar.gz",
				rowHost:      "prod-web-01",
				snapshot: sftpclient.TransferSnapshot{
					ID:          10,
					QueueOrder:  1,
					Operation:   sftpclient.OperationUpload,
					State:       sftpclient.TransferCompleted,
					Source:      "E:\\app-release.tar.gz",
					Destination: "/opt/deploy/app-release.tar.gz",
					BytesDone:   1024,
					BytesTotal:  1024,
					FinishedAt:  now,
				},
			},
			{
				id:           2,
				owner:        remoteTab.view,
				originWindow: w,
				title:        "nginx.conf",
				searchTitle:  "nginx.conf",
				rowHost:      "prod-web-01",
				conflict:     true,
				snapshot: sftpclient.TransferSnapshot{
					ID:          11,
					QueueOrder:  2,
					Operation:   sftpclient.OperationUpload,
					State:       sftpclient.TransferFailed,
					Conflict:    sftpclient.DestinationExists,
					Retryable:   true,
					Source:      "E:\\nginx.conf",
					Destination: "/etc/nginx/nginx.conf",
				},
			},
			{
				id:           3,
				owner:        session.files,
				originWindow: nil, // main window transfer
				title:        "main-only.log",
				searchTitle:  "main-only.log",
				rowHost:      "prod-web-01",
				snapshot: sftpclient.TransferSnapshot{
					ID:          12,
					QueueOrder:  3,
					Operation:   sftpclient.OperationDownload,
					State:       sftpclient.TransferCompleted,
					Source:      "/var/log/main-only.log",
					Destination: "E:\\main-only.log",
					BytesDone:   512,
					BytesTotal:  512,
					FinishedAt:  now,
				},
			},
		}

		// Filter dropdown & search check
		w.collectTransferDockEntries()
		if w.transferDock.counts[dockFilterAll] != 2 || w.transferDock.counts[dockFilterAttention] != 1 || w.transferDock.counts[dockFilterEnded] != 1 {
			t.Fatalf("unexpected dock counts: %+v", w.transferDock.counts)
		}
		w.transferDock.filter = dockFilterAttention
		w.collectTransferDockEntries()
		if len(w.transferDock.rows) != 1 || w.transferDock.rows[0].entryID != 2 {
			t.Fatalf("attention filter rows = %+v, want entry 2", w.transferDock.rows)
		}
		w.transferDock.filter = dockFilterAll
		w.transferDock.query = "nginx"
		w.collectTransferDockEntries()
		if len(w.transferDock.rows) != 1 || w.transferDock.rows[0].entryID != 2 {
			t.Fatalf("search query rows = %+v, want entry 2", w.transferDock.rows)
		}
		w.transferDock.query = ""
		w.collectTransferDockEntries()

		// Interrupted transfers must NOT be cleared by Clear Ended.
		state.transfers.entries = append(state.transfers.entries, transferEntry{
			id:           4,
			owner:        remoteTab.view,
			originWindow: w,
			title:        "interrupted.bin",
			searchTitle:  "interrupted.bin",
			rowHost:      "prod-web-01",
			snapshot: sftpclient.TransferSnapshot{
				ID:          13,
				QueueOrder:  4,
				Operation:   sftpclient.OperationDownload,
				State:       sftpclient.TransferInterrupted,
				Retryable:   true,
				Source:      "/var/log/interrupted.bin",
				Destination: "E:\\interrupted.bin",
			},
		})
		w.collectTransferDockEntries()
		if w.transferDock.endedCount != 1 {
			t.Fatalf("endedCount = %d, want 1 (interrupted entry must not count as clearable)", w.transferDock.endedCount)
		}

		// Scoped clear ended: clears entry 1 (detached ended), keeps entry 2 (conflict), entry 3 (main window), and entry 4 (interrupted).
		if !w.clickTransferDock(hitSFTPTransferDockClear) {
			t.Fatal("clear click was not handled")
		}
		var ids []int
		for _, e := range state.transfers.entries {
			if !e.removed {
				ids = append(ids, e.id)
			}
		}
		if len(ids) != 3 || ids[0] != 2 || ids[1] != 3 || ids[2] != 4 {
			t.Fatalf("remaining entries after scoped clear = %v, want [2 3 4]", ids)
		}

		// Stale target guard: mutate QueueOrder after capture and confirm resolveDockTarget rejects it.
		w.collectTransferDockEntries()
		for i := range state.transfers.entries {
			if state.transfers.entries[i].id == 2 {
				state.transfers.entries[i].snapshot.QueueOrder = 99
			}
		}
		if _, _, _, _, ok := w.resolveDockTarget(2, true); ok {
			t.Fatal("resolveDockTarget must reject stale attempt mismatch")
		}
	})
}

func TestDetachedSFTPTransferDockTwoWindowsOriginIsolation(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		stateA, _, wA, _, remoteTabA, _, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(stateA, application)
		if !stateA.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach workspace A")
		}

		stateB, _, wB, localTabB, _, _, localDirB := openSFTPWorkspaceFixture(t)
		useTestApplication(stateB, application)
		if !stateB.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach workspace B")
		}

		// Group both states so dropStates() links window A and window B.
		group := NewGroup()
		group.members = []*State{stateA, stateB}
		stateA.options.Group, stateB.options.Group = group, group
		stateA.transfers.close()
		stateB.transfers.close()

		// Simulate cross-window paste: source remote file from window A downloaded into window B's detached local tab.
		req := sftpDownloadRequest{
			view:      remoteTabA.view,
			remoteDir: "/home/test",
			entry:     sftpclient.Entry{Name: "notes.txt", Size: 11},
			localPath: filepath.Join(localDirB, "notes.txt"),
			policy:    sftpclient.ExistingReplace,
		}
		if queued := stateB.startSFTPDownloads(localTabB.view, []sftpDownloadRequest{req}); queued != 1 {
			t.Fatalf("queued = %d, want 1", queued)
		}
		waitSFTPWorkspace(t, stateA, func() bool {
			return workspaceTransferCompleted(remoteTabA.view, sftpclient.OperationDownload, req.localPath)
		})

		if stateA.transfers.open || stateB.transfers.open {
			t.Fatalf("cross-window detached download must not wake either main transfer center: A=%t B=%t",
				stateA.transfers.open, stateB.transfers.open)
		}
		wA.collectTransferDockEntries()
		wB.collectTransferDockEntries()
		if len(wA.transferDock.rows) != 0 {
			t.Fatalf("window A dock rows = %d, want 0", len(wA.transferDock.rows))
		}
		if len(wB.transferDock.rows) != 1 {
			t.Fatalf("window B dock rows = %d, want 1", len(wB.transferDock.rows))
		}
	})
}

func TestDetachedSFTPTransferDockSplitterAndDropIsolation(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, w, _, _, _, localDir := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		win := openDetachedSFTPWorkspaceHeadless(t, state, w, 1180, 740, 1)

		splitHit, ok := hitByIDSnapshot(win.Snapshot().Hits, hitSFTPTransferDockSplit)
		if !ok {
			t.Fatal("missing transfer dock splitter hit")
		}
		cx := splitHit.Bounds.X + splitHit.Bounds.Width/2
		cy := splitHit.Bounds.Y + splitHit.Bounds.Height/2
		initialDockH := w.transferDock.bounds.Height

		// Drag splitter upward by 80px to grow the bottom transfer dock.
		if err := win.Driver().Move(cx, cy); err != nil {
			t.Fatal(err)
		}
		if err := win.Driver().Press(cx, cy, gfx.PointerButtonPrimary); err != nil {
			t.Fatal(err)
		}
		if err := win.Driver().Move(cx, cy-80); err != nil {
			t.Fatal(err)
		}
		if err := win.Driver().Release(cx, cy-80, gfx.PointerButtonPrimary); err != nil {
			t.Fatal(err)
		}
		if err := win.Rest(); err != nil {
			t.Fatal(err)
		}
		if w.transferDock.bounds.Height <= initialDockH+40 {
			t.Fatalf("dock height after drag up = %.1f, want > %.1f", w.transferDock.bounds.Height, initialDockH+40)
		}

		// Double-clicking the splitter resets dock height back to default.
		res := w.pointer(gfx.PointerEvent{
			Kind:       gfx.PointerDown,
			Button:     gfx.PointerButtonPrimary,
			ClickCount: 2,
			Target:     hitSFTPTransferDockSplit,
		})
		if !res.Handled {
			t.Fatal("double-click on transfer dock splitter was not handled")
		}
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if w.transferDock.bounds.Height != sftpTransferDockDefaultHeight {
			t.Fatalf("dock height after double-click reset = %.1f, want %.1f", w.transferDock.bounds.Height, sftpTransferDockDefaultHeight)
		}

		// File drop landing over the bottom transfer dock must not upload into upper panes.
		before := len(state.transfers.entries)
		dropX := w.transferDock.bounds.X + w.transferDock.bounds.Width/2
		dropY := w.transferDock.bounds.Y + w.transferDock.bounds.Height/2
		dropRes := w.fileDrop(gfx.FileDropEvent{
			Phase: gfx.FileDropDrop,
			X:     dropX,
			Y:     dropY,
			Paths: []string{filepath.Join(localDir, "local.yml")},
		})
		if !dropRes.Handled {
			t.Fatal("file drop over transfer dock should be consumed")
		}
		if len(state.transfers.entries) != before {
			t.Fatalf("file drop over transfer dock unexpectedly queued transfers: before=%d after=%d", before, len(state.transfers.entries))
		}
	})
}

// TestCaptureDetachedSFTPTransferDockScreenshots renders real headless PNG
// screenshots of the detached files window when MOTTY_CAPTURE_DOCK_SHOT_DIR is set.
func TestCaptureDetachedSFTPTransferDockScreenshots(t *testing.T) {
	outDir := os.Getenv("MOTTY_CAPTURE_DOCK_SHOT_DIR")
	if outDir == "" {
		t.Skip("set MOTTY_CAPTURE_DOCK_SHOT_DIR to capture headless screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, w, _, remoteTab, _, localDir := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)
		state.setLanguage(i18n.Chinese)

		// Add a few realistic local files for the left pane.
		for _, sample := range []struct {
			name string
			size int
		}{
			{"motty-linux-amd64.tar.gz", 4096},
			{"release-notes-v2.8.md", 1024},
			{"nginx-upstream.conf", 512},
			{"migrations-202612.sql", 2048},
		} {
			_ = os.WriteFile(filepath.Join(localDir, sample.name), make([]byte, sample.size), 0o600)
		}
		w.refreshSide(0)
		waitSFTPWorkspace(t, state, func() bool {
			return len(w.sideFolder(0).rows) >= 5
		})

		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		w.transferDock.height = 248

		now := time.Now()
		host := newTransferHost("prod-web-01", "10.24.0.18")
		// Use a detached mock owner so background refreshes of remoteTab.view
		// do not archive the synthetic showcase snapshots between frames.
		mockOwner := &sftpView{detached: w, worker: &sftpclient.Worker{}}
		state.transfers.entries = []transferEntry{
			{
				id:           1,
				owner:        mockOwner,
				originWindow: w,
				host:         host,
				server:       "prod-web-01",
				address:      "10.24.0.18",
				snapshot: sftpclient.TransferSnapshot{
					ID:             101,
					QueueOrder:     1,
					Operation:      sftpclient.OperationUpload,
					State:          sftpclient.TransferRunning,
					Source:         filepath.Join(localDir, "motty-linux-amd64.tar.gz"),
					Destination:    "/opt/motty/deploy/motty-linux-amd64.tar.gz",
					BytesDone:      48 * 1024 * 1024,
					BytesTotal:     84 * 1024 * 1024,
					BytesPerSecond: 12 * 1024 * 1024,
					StartedAt:      now.Add(-4 * time.Second),
				},
			},
			{
				id:           2,
				owner:        mockOwner,
				originWindow: w,
				host:         host,
				server:       "prod-web-01",
				address:      "10.24.0.18",
				snapshot: sftpclient.TransferSnapshot{
					ID:             102,
					QueueOrder:     2,
					Operation:      sftpclient.OperationDownload,
					State:          sftpclient.TransferRunning,
					Source:         "/opt/motty/deploy/access-2026-12-29.log.gz",
					Destination:    filepath.Join(localDir, "access-2026-12-29.log.gz"),
					BytesDone:      96 * 1024 * 1024,
					BytesTotal:     128 * 1024 * 1024,
					BytesPerSecond: 6 * 1024 * 1024,
					StartedAt:      now.Add(-15 * time.Second),
				},
			},
			{
				id:            3,
				owner:         mockOwner,
				originWindow:  w,
				host:          host,
				server:        "backup-s3-gw",
				address:       "10.24.0.42",
				sourceServer:  "prod-web-01",
				sourceAddress: "10.24.0.18",
				snapshot: sftpclient.TransferSnapshot{
					ID:          103,
					QueueOrder:  3,
					Operation:   sftpclient.OperationDirectCopy,
					State:       sftpclient.TransferQueued,
					Source:      "/opt/motty/deploy/db-snapshot-prod.dump",
					Destination: "/var/backups/prod/db-snapshot-prod.dump",
					BytesTotal:  236 * 1024 * 1024,
					QueuedAt:    now.Add(-2 * time.Second),
				},
			},
			{
				id:           4,
				owner:        mockOwner,
				originWindow: w,
				host:         host,
				server:       "prod-web-01",
				address:      "10.24.0.18",
				conflict:     true,
				snapshot: sftpclient.TransferSnapshot{
					ID:          104,
					QueueOrder:  4,
					Operation:   sftpclient.OperationUpload,
					State:       sftpclient.TransferFailed,
					Conflict:    sftpclient.DestinationExists,
					Retryable:   true,
					Source:      filepath.Join(localDir, "nginx-upstream.conf"),
					Destination: "/opt/motty/deploy/nginx-upstream.conf",
					BytesTotal:  4620,
					Error:       "目标文件已存在",
				},
			},
			{
				id:           5,
				owner:        mockOwner,
				originWindow: w,
				host:         host,
				server:       "prod-web-01",
				address:      "10.24.0.18",
				snapshot: sftpclient.TransferSnapshot{
					ID:          105,
					QueueOrder:  5,
					Operation:   sftpclient.OperationUpload,
					State:       sftpclient.TransferCompleted,
					Source:      filepath.Join(localDir, "release-notes-v2.8.md"),
					Destination: "/opt/motty/deploy/release-notes-v2.8.md",
					BytesDone:   18432,
					BytesTotal:  18432,
					StartedAt:   now.Add(-20 * time.Second),
					FinishedAt:  now.Add(-19 * time.Second),
				},
			},
		}
		_ = remoteTab
		state.rebuildTransferCenter()
		w.transferDock.selectedID = 1

		// Dark theme screenshot
		win := openDetachedSFTPWorkspaceHeadless(t, state, w, 1240, 760, 2)
		if err := win.Screenshot(filepath.Join(outDir, "detached-sftp-transfer-dock-dark.png")); err != nil {
			t.Fatal(err)
		}

		// Dark theme with row detail popover open
		w.transferDock.details.pinned = 1
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := win.Advance(300 * time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if err := win.Screenshot(filepath.Join(outDir, "detached-sftp-transfer-dock-detail.png")); err != nil {
			t.Fatal(err)
		}
		w.transferDock.details.dismiss()

		// Light theme screenshot
		state.setAppearance(appearanceLight)
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := win.Advance(100 * time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if err := win.Screenshot(filepath.Join(outDir, "detached-sftp-transfer-dock-light.png")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDetachedSFTPTransferDockReviewRegressions(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		stateA, _, wA, _, remoteTabA, _, localDirA := openSFTPWorkspaceFixture(t)
		useTestApplication(stateA, application)
		if !stateA.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach workspace A")
		}

		stateB, _, wB, localTabB, remoteTabB, _, localDirB := openSFTPWorkspaceFixture(t)
		useTestApplication(stateB, application)
		if !stateB.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach workspace B")
		}

		group := NewGroup()
		group.members = []*State{stateA, stateB}
		stateA.options.Group, stateB.options.Group = group, group

		// 1. P1 #1: Entries created in stateA and stateB both displayed in wB must have distinct global IDs.
		fB := filepath.Join(localDirB, "from-b.txt")
		_ = os.WriteFile(fB, []byte("hello-b"), 0o600)
		wB.queueLocalPathsToTab(remoteTabB, []string{fB}, remoteTabB.view.path)
		waitSFTPWorkspace(t, stateB, func() bool {
			return workspaceTransferCompleted(remoteTabB.view, sftpclient.OperationUpload, "/home/test/from-b.txt")
		})
		req := sftpDownloadRequest{
			view:      remoteTabA.view,
			remoteDir: "/home/test",
			entry:     sftpclient.Entry{Name: "notes.txt", Size: 11},
			localPath: filepath.Join(localDirB, "notes.txt"),
			policy:    sftpclient.ExistingReplace,
		}
		if queued := stateB.startSFTPDownloads(localTabB.view, []sftpDownloadRequest{req}); queued != 1 {
			t.Fatalf("queued = %d, want 1", queued)
		}
		waitSFTPWorkspace(t, stateA, func() bool {
			return workspaceTransferCompleted(remoteTabA.view, sftpclient.OperationDownload, req.localPath)
		})
		wB.collectTransferDockEntries()
		if len(wB.transferDock.rows) != 2 {
			t.Fatalf("wB dock rows = %d, want 2", len(wB.transferDock.rows))
		}
		if wB.transferDock.rows[0].entryID == wB.transferDock.rows[1].entryID {
			t.Fatalf("cross-window entry IDs collided: %d", wB.transferDock.rows[0].entryID)
		}

		// 2. P1 #2: Shortcuts while dock search is focused must not act on upper SFTP panes (e.g. Ctrl+W must not close tab).
		tabsBefore := wB.totalTabCount()
		res := wB.shortcut(gfx.KeyEvent{
			Text:      "w",
			Modifiers: gfx.ModifierControl,
			Target:    hitSFTPTransferDockSearch,
		})
		if res.Handled || wB.totalTabCount() != tabsBefore {
			t.Fatalf("Ctrl+W in dock search was hijacked: handled=%t tabs=%d->%d", res.Handled, tabsBefore, wB.totalTabCount())
		}

		// 3. P1 #3: Enter on focused dock row delete button MUST work.
		delID := wB.transferDock.rows[0].entryID
		rowKeyRes := wB.key(gfx.KeyEvent{
			Key:    gfx.KeyEnter,
			Target: hitSFTPTransferDockRowDel.At(delID),
		})
		if !rowKeyRes.Handled {
			t.Fatal("Enter on focused dock row delete button was not handled")
		}
		wB.collectTransferDockEntries()
		if len(wB.transferDock.rows) != 1 {
			t.Fatalf("dock rows after keyboard delete = %d, want 1", len(wB.transferDock.rows))
		}

		// 4. P1 #4 & P2 #7: Typing into dock search filters on the very next Frame(), and stays visible if narrowed below 820px.
		winB := openDetachedSFTPWorkspaceHeadless(t, stateB, wB, 1180, 740, 1)
		wB.transferDock.search.SetText("zzz-no-match")
		if err := winB.Frame(); err != nil {
			t.Fatal(err)
		}
		if len(wB.transferDock.rows) != 0 {
			t.Fatalf("dock search did not filter on the very next Frame(): rows=%d", len(wB.transferDock.rows))
		}
		// Narrow window below 820px while query is active: search field must remain rendered so user can clear it.
		winNarrow := openDetachedSFTPWorkspaceHeadless(t, stateB, wB, 768, 700, 1)
		if _, ok := hitByIDSnapshot(winNarrow.Snapshot().Hits, hitSFTPTransferDockSearch); !ok {
			t.Fatal("active search query became hidden when window narrowed to 768px")
		}
		wB.transferDock.search.SetText("")
		if err := winNarrow.Frame(); err != nil {
			t.Fatal(err)
		}
		if len(wB.transferDock.rows) != 1 {
			t.Fatalf("clearing search did not restore row: rows=%d", len(wB.transferDock.rows))
		}

		// 5. P2 #6: Intermediate widths (768px and 888px) must keep trailing Actions column inside transferDock.bounds.
		for _, width := range []int{768, 888} {
			winW := openDetachedSFTPWorkspaceHeadless(t, stateB, wB, width, 700, 1)
			remainingID := wB.transferDock.rows[0].entryID
			delHit, ok := hitByIDSnapshot(winW.Snapshot().Hits, hitSFTPTransferDockRowDel.At(remainingID))
			if !ok {
				t.Fatalf("width %d: missing row delete button hit", width)
			}
			if delHit.Bounds.Right() > wB.transferDock.bounds.Right()+1 {
				t.Fatalf("width %d: actions button clipped (right=%.1f > dock right=%.1f)", width, delHit.Bounds.Right(), wB.transferDock.bounds.Right())
			}
		}

		// 6. P1 #5: Armed file drag releasing over transfer dock must cancel cleanly instead of sticking.
		wB.drag.armed = true
		dropX := wB.transferDock.bounds.X + wB.transferDock.bounds.Width/2
		dropY := wB.transferDock.bounds.Y + wB.transferDock.bounds.Height/2
		wB.pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: dropX, Y: dropY})
		if wB.drag.armed || wB.drag.active {
			t.Fatal("armed file drag got stuck after PointerUp over transfer dock")
		}

		// 7. P2 #8: Host privacy masks route text & search live.
		stateA.hostPrivacy.enabled = true
		stateA.hostPrivacy.maskName = true
		stateA.hostPrivacy.maskAddress = true
		stateA.rebuildTransferCenter()
		stateB.hostPrivacy.enabled = true
		stateB.hostPrivacy.maskName = true
		stateB.hostPrivacy.maskAddress = true
		stateB.rebuildTransferCenter()
		wB.transferDock.search.SetText("Production")
		if err := winB.Frame(); err != nil {
			t.Fatal(err)
		}
		if len(wB.transferDock.rows) != 0 {
			t.Fatalf("host privacy failed to hide masked hostname from dock search: rows=%d", len(wB.transferDock.rows))
		}
		wB.transferDock.search.SetText("")
		if err := winB.Frame(); err != nil {
			t.Fatal(err)
		}

		// 8. Hover / pinned detail popover opens on row click and closes on Escape.
		rowID := wB.transferDock.rows[0].entryID
		if !wB.clickTransferDock(hitSFTPTransferDockRow.At(rowID)) {
			t.Fatal("clicking dock row did not pin detail popover")
		}
		if err := winB.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := winB.Frame(); err != nil {
			t.Fatal(err)
		}
		if !wB.transferDock.details.open {
			t.Fatal("transfer detail popover did not open after pinning dock row")
		}
		escRes := wB.key(gfx.KeyEvent{Key: gfx.KeyEscape})
		if !escRes.Handled || wB.transferDock.details.open || wB.transferDock.details.pinned != 0 {
			t.Fatal("Escape did not dismiss pinned dock transfer detail popover")
		}

		_ = wA
		_ = localDirA
	})
}

func TestDetachedSFTPTransferDockAdoptPreservesUniqueIDs(t *testing.T) {
	a, src, _, ra := openTestSFTP(t)
	b, dst, _, rb := openTestSFTP(t)
	dir := t.TempDir()
	upload := func(st *State, s *Session, name string) {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte("new content"), 0o600); err != nil {
			t.Fatal(err)
		}
		st.queueSFTPUploadTo(s.files, f, false, "/home/test")
		waitSFTP(t, st, s, func(v *sftpView) bool { return len(st.transfers.entries) > 0 && st.transfers.entries[0].conflict })
	}
	upload(b, dst, "notes.txt")
	upload(a, src, "notes.txt")
	a.clickTransferConflict(src.files, hitTransferConflictCancel)
	b.clickTransferConflict(dst.files, hitTransferConflictCancel)
	b.adoptTransfers(a.detachTransfers(src.files, nil))
	if b.transfers.entries[0].id == b.transfers.entries[1].id {
		t.Fatalf("adopted transfer collided with existing entry ID %d", b.transfers.entries[0].id)
	}
	b.clickTransferCenter(hitTransfersReplace.At(b.transfers.entries[1].id))
	waitSFTP(t, b, dst, func(v *sftpView) bool {
		b.refreshSFTPTransfers(src.files)
		return !transferActive(b.transfers.entries[0].snapshot) && !transferActive(b.transfers.entries[1].snapshot)
	})
	if got := string(remoteFileContent(ra, "/home/test/notes.txt")); got != "new content" {
		t.Fatalf("adopted entry A Replace did not overwrite A's remote file: got %q", got)
	}
	if got := string(remoteFileContent(rb, "/home/test/notes.txt")); got != "hello world" {
		t.Fatalf("moving A into B allowed A's Replace to overwrite B's file: got %q", got)
	}
}

func TestDetachedSFTPTransferDockConflictSafetyAndFrozenPress(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		// 1. Ordinary conflict in detached dock must NOT offer an ambiguous Resume button.
		st, _, w, _, rt, remote, dir := openSFTPWorkspaceFixture(t)
		useTestApplication(st, application)
		if !st.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		f := filepath.Join(dir, "notes.txt")
		if err := os.WriteFile(f, []byte("unrelated-content"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.queueLocalPathsToTab(rt, []string{f}, rt.view.path)
		waitSFTPWorkspace(t, st, func() bool { return w.transferConflictOpen() })
		w.click(hitTransferConflictCancel)
		win := openDetachedSFTPWorkspaceHeadless(t, st, w, 1180, 740, 1)
		entryID := st.transfers.entries[0].id
		if _, ok := hitByIDSnapshot(win.Snapshot().Hits, hitSFTPTransferDockRowRep.At(entryID)); !ok {
			t.Fatal("expected Replace conflict button on dock row after dismissing modal")
		}
		if _, ok := hitByIDSnapshot(win.Snapshot().Hits, hitSFTPTransferDockRowSkip.At(entryID)); !ok {
			t.Fatal("expected Skip conflict button on dock row after dismissing modal")
		}
		for _, h := range win.Snapshot().Hits {
			if h.Label == st.messages.Transfers.Resume {
				t.Fatalf("dock conflict row must not offer ambiguous Resume button: %+v", h)
			}
		}
		if got := string(remoteFileContent(remote, "/home/test/notes.txt")); got != "hello world" {
			t.Fatalf("remote file unexpectedly changed: %q", got)
		}

		// 2. Cross-window conflict: dock must hide conflict buttons while main window modal is showing,
		//    and once modal closes, a mid-press QueueOrder change must reject the stale release.
		a, session, _, _ := openTestSFTP(t)
		b, _, wB, localB, _, _, dirB := openSFTPWorkspaceFixture(t)
		useTestApplication(b, application)
		if !b.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach workspace B")
		}
		g := NewGroup()
		g.members = []*State{a, b}
		a.options.Group, b.options.Group = g, g
		defer func() { a.options.Group, b.options.Group = nil, nil }()

		dstFile := filepath.Join(dirB, "notes.txt")
		if err := os.WriteFile(dstFile, []byte("first"), 0o600); err != nil {
			t.Fatal(err)
		}
		req := sftpDownloadRequest{
			view:      session.files,
			remoteDir: "/home/test",
			entry:     sftpclient.Entry{Name: "notes.txt"},
			localPath: dstFile,
			policy:    sftpclient.ExistingFail,
		}
		if b.startSFTPDownloads(localB.view, []sftpDownloadRequest{req}) != 1 {
			t.Fatal("download not queued")
		}
		waitSFTP(t, a, session, func(v *sftpView) bool { return a.transferConflictShowing(v) })
		winB := openDetachedSFTPWorkspaceHeadless(t, b, wB, 1180, 740, 1)
		id := a.transfers.entries[0].id
		if _, ok := hitByIDSnapshot(winB.Snapshot().Hits, hitSFTPTransferDockRowRep.At(id)); ok {
			t.Fatal("dock must suppress Replace button while owner state's conflict modal is open")
		}
		// Close modal on A, then press Replace in B, requeue to bump QueueOrder, repaint, and release.
		a.clickTransferConflict(session.files, hitTransferConflictCancel)
		if err := winB.Frame(); err != nil {
			t.Fatal(err)
		}
		repHit, ok := hitByIDSnapshot(winB.Snapshot().Hits, hitSFTPTransferDockRowRep.At(id))
		if !ok {
			t.Fatal("expected Replace button in B dock after A modal closed")
		}
		x, y := repHit.Bounds.X+repHit.Bounds.Width/2, repHit.Bounds.Y+repHit.Bounds.Height/2
		if err := winB.Press(x, y); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dstFile, []byte("second"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldOrder := a.transfers.entries[0].snapshot.QueueOrder
		if !session.files.worker.Retry(a.transfers.entries[0].snapshot.ID, sftpclient.ExistingFail) {
			t.Fatal("could not requeue conflict")
		}
		waitSFTP(t, a, session, func(v *sftpView) bool {
			return a.transfers.entries[0].conflict && a.transfers.entries[0].snapshot.QueueOrder != oldOrder
		})
		a.clickTransferConflict(session.files, hitTransferConflictCancel)
		if err := winB.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := winB.Release(x, y); err != nil {
			t.Fatal(err)
		}
		waitSFTP(t, a, session, func(v *sftpView) bool { return !transferActive(a.transfers.entries[0].snapshot) })
		data, _ := os.ReadFile(dstFile)
		if string(data) != "second" {
			t.Fatalf("stale press authorized overwrite on newer conflict attempt: got %q", string(data))
		}
	})
}

func TestDetachedSFTPTransferDockRedetachAndFallbackOrigin(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		// 1. Task queued while docked back to main must NOT appear in re-detached dock or be cleared by it.
		st, _, w, _, rt, _, dir := openSFTPWorkspaceFixture(t)
		useTestApplication(st, application)
		if !st.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		w.queueLocalPathsToTab(rt, []string{filepath.Join(dir, "local.yml")}, rt.view.path)
		waitSFTPWorkspace(t, st, func() bool {
			return workspaceTransferCompleted(rt.view, sftpclient.OperationUpload, "/home/test/local.yml")
		})
		st.dockSFTPWorkspaceToMain(true)
		afterPath := filepath.Join(dir, "after.txt")
		if err := os.WriteFile(afterPath, []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.queueLocalPathsToTab(rt, []string{afterPath}, rt.view.path)
		waitSFTPWorkspace(t, st, func() bool {
			return workspaceTransferCompleted(rt.view, sftpclient.OperationUpload, "/home/test/after.txt")
		})
		if !st.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not re-detach SFTP workspace")
		}
		w.collectTransferDockEntries()
		if len(w.transferDock.rows) != 1 || st.transfers.entries[w.transferDock.rows[0].index].title != "local.yml" {
			t.Fatalf("docked upload leaked into re-detached dock: rows=%d", len(w.transferDock.rows))
		}
		w.clearEndedDockTransfers()
		if len(st.transfers.entries) != 1 || st.transfers.entries[0].title != "after.txt" {
			t.Fatalf("dock clear removed task queued while docked: entries=%d", len(st.transfers.entries))
		}

		// 2. Direct copy started while detached falling back after docking back must NOT wake main center.
		st2, s2, _, _, rt2, remote2, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(st2, application)
		if !st2.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach workspace 2")
		}
		st2.transfers.close()
		fake := s2.conn.(*fakeConn)
		remote2.mu.Lock()
		remote2.entries["/home/test/target"] = nil
		remote2.mu.Unlock()
		gate := make(chan struct{})
		fake.mu.Lock()
		fake.exec = func(ctx context.Context, _ string, _ int) (sshconn.ExecResult, error) {
			select {
			case <-ctx.Done():
				return sshconn.ExecResult{}, ctx.Err()
			case <-gate:
			}
			return sshconn.ExecResult{ExitCode: 1, Stdout: []byte("motty-direct-exists\n")}, nil
		}
		fake.mu.Unlock()
		if !st2.queueSameServerCopies(rt2.view, copySourceFromView(rt2.view), "/home/test", "/home/test/target", []sftpclient.Entry{{Name: "notes.txt", Size: 11}}) {
			close(gate)
			t.Fatal("direct copy did not queue")
		}
		st2.dockSFTPWorkspaceToMain(true)
		close(gate)
		waitSFTPWorkspace(t, st2, func() bool {
			for _, e := range st2.transfers.entries {
				if e.snapshot.Operation == sftpclient.OperationRemoteCopy {
					return true
				}
			}
			return false
		})
		if st2.transfers.open {
			t.Fatal("automatic streamed fallback opened main transfer center")
		}
	})
}

func TestDetachedSFTPTransferDockHeadlessUIRegressions(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		st, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(st, application)
		st.setLanguage(i18n.Russian)
		if !st.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		mock := &sftpView{detached: w, worker: &sftpclient.Worker{}}
		for i := 1; i <= 48; i++ {
			ss := sftpclient.TransferSnapshot{
				ID:          uint64(i),
				QueueOrder:  uint64(i),
				State:       sftpclient.TransferCompleted,
				Operation:   sftpclient.OperationDownload,
				Source:      fmt.Sprintf("/logs/item%02d-%s.txt", i, strings.Repeat("long", 12)),
				Destination: "D:/longpath/long.txt",
				BytesTotal:  98766544,
				BytesDone:   52647722,
			}
			switch i {
			case 1:
				ss.State = sftpclient.TransferRunning
				ss.BytesPerSecond = 654222
			case 2:
				ss.State = sftpclient.TransferFailed
				ss.Retryable = true
				ss.Error = "fail"
			case 3:
				ss.State = sftpclient.TransferQueued
			}
			st.transfers.entries = append(st.transfers.entries, transferEntry{
				id:           i,
				originWindow: w,
				owner:        mock,
				server:       "MyHost",
				address:      "root@10.1.2.3:22",
				snapshot:     ss,
			})
		}
		st.rebuildTransferCenter()
		win := openDetachedSFTPWorkspaceHeadless(t, st, w, 1180, 740, 1)
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		mid := func(id gfx.ID) (float32, float32) {
			hit, ok := hitByIDSnapshot(win.Snapshot().Hits, id)
			if !ok {
				t.Fatalf("missing hit %v", id)
			}
			return hit.Bounds.X + hit.Bounds.Width/2, hit.Bounds.Y + hit.Bounds.Height/2
		}
		d := &w.transferDock

		// 1. Queued row (id=3) exposes individual Pause button (#14).
		if _, ok := hitByIDSnapshot(win.Snapshot().Hits, hitSFTPTransferDockRowPlay.At(3)); !ok {
			t.Fatal("queued transfer row must expose Pause button")
		}

		// 1b. Hovering a dock icon button renders its tooltip inside the detached window.
		tx, ty := mid(hitSFTPTransferDockToggle)
		must(win.Move(tx, ty))
		must(win.Wait(time.Second))
		foundTooltip := false
		for _, lbl := range win.Snapshot().Labels {
			if lbl.Layer == tooltipLayer && lbl.Value == st.messages.Transfers.DockToggle {
				foundTooltip = true
				break
			}
		}
		if !foundTooltip {
			t.Fatalf("dock icon button hover did not paint tooltip %q on tooltipLayer", st.messages.Transfers.DockToggle)
		}
		must(win.Move(10, 10))
		must(win.Rest())

		// 2. Russian locale at 880x420 keeps Clear and Retry buttons unclipped (#9).
		d.search.SetText("item")
		must(win.Resize(880, 420))
		must(win.Rest())
		if h, ok := hitByIDSnapshot(win.Snapshot().Hits, hitSFTPTransferDockClear); !ok || h.Bounds.Width < 22 {
			t.Fatalf("clear history clipped at 880x420 in Russian: found=%t bounds=%+v", ok, h.Bounds)
		}
		d.search.SetText("")
		must(win.Resize(1180, 740))
		must(win.Rest())

		// 3. Subtab drag and marquee drag releasing over dock cancel cleanly (#7).
		x, y := mid(sftpPaneSubtabHits[0].At(0))
		must(win.Press(x, y))
		must(win.Move(x+65, y+20))
		must(win.Move(x+65, d.bounds.Y+80))
		must(win.Release(x+65, d.bounds.Y+80))
		must(win.Rest())
		if w.subtabDrag.armed || w.subtabDrag.active {
			t.Fatal("subtab drag survived pointer up over dock")
		}

		r := w.ui.list[0]
		x, y = r.X+40, r.Y+r.Height-40
		must(win.Press(x, y))
		must(win.Move(x+20, y-25))
		must(win.Move(x+45, d.bounds.Y+90))
		must(win.Release(x+45, d.bounds.Y+90))
		must(win.Rest())
		if w.marquee.armed || w.marquee.active {
			t.Fatal("marquee drag survived pointer up over dock")
		}

		// 4. Scrolling dismisses pinned detail card; typing search resets scroll offset to 0 (#11).
		x, y = mid(hitSFTPTransferDockRow.At(1))
		must(win.Click(x, y))
		must(win.Rest())
		if !d.details.open {
			t.Fatal("expected detail card open after clicking row")
		}
		must(win.Scroll(gfx.ScrollEvent{X: x + 220, Y: y, DeltaY: 1}))
		must(win.Rest())
		if d.listBox.ScrollState().Offset <= 0 {
			t.Fatal("expected dock list to scroll down")
		}
		if d.details.open {
			t.Fatal("list scrolled without dismissing pinned detail card")
		}
		must(win.Click(mid(hitSFTPTransferDockSearch)))
		must(win.Type("item"))
		must(win.Rest())
		if d.listBox.ScrollState().Offset != 0 {
			t.Fatalf("search retained old scroll offset %.1f", d.listBox.ScrollState().Offset)
		}

		// 5. Select keyboard operation (Shift+Tab -> Enter -> Down -> Enter) and Ctrl+W guard (#6).
		must(win.Driver().Key(gfx.KeyTab, gfx.ModifierShift))
		must(win.Rest())
		must(win.Driver().Key(gfx.KeyEnter, 0))
		must(win.Rest())
		// While Select overlay is open, Ctrl+W must NOT close any pane tab.
		_, err := win.Driver().Shortcut('w')
		must(err)
		if w.totalTabCount() != 2 {
			t.Fatalf("Ctrl+W while Select dropdown open closed a pane tab: tabs=%d", w.totalTabCount())
		}
		must(win.Driver().Key(gfx.KeyDown, 0))
		must(win.Rest())
		must(win.Driver().Key(gfx.KeyEnter, 0))
		must(win.Rest())
		if d.filter != dockFilterRunning {
			t.Fatalf("Enter, Down, Enter did not select Running filter: got %d", d.filter)
		}
	})
}

func TestDetachedSFTPTransferDockCrossWindowPrivacyRevealAndCleanup(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		a, _, _, _, ra, _, _ := openSFTPWorkspaceFixture(t)
		b, _, wb, lb, _, _, dir := openSFTPWorkspaceFixture(t)
		g := NewGroup()
		g.members = []*State{a, b}
		a.options.Group, b.options.Group = g, g
		defer func() { a.options.Group, b.options.Group = nil, nil }()
		for _, st := range []*State{a, b} {
			useTestApplication(st, application)
			if !st.detachSFTPWorkspaceAt(nil) {
				t.Fatal("could not detach SFTP workspace")
			}
			st.transfers.close()
		}

		// Cross-window download from A remote into B local.
		req := sftpDownloadRequest{
			view:      ra.view,
			remoteDir: "/home/test",
			entry:     sftpclient.Entry{Name: "notes.txt", Size: 11},
			localPath: filepath.Join(dir, "notes.txt"),
			policy:    sftpclient.ExistingReplace,
		}
		if b.startSFTPDownloads(lb.view, []sftpDownloadRequest{req}) != 1 {
			t.Fatal("cross-window download did not queue")
		}
		waitSFTPWorkspace(t, a, func() bool { return len(a.transfers.entries) > 0 && a.transfers.active == 0 })
		wb.collectTransferDockEntries()
		if len(wb.transferDock.rows) != 1 {
			t.Fatalf("B dock rows = %d, want 1", len(wb.transferDock.rows))
		}

		// 1. Reveal failure on B's dock routes toast to wb.notices via detached window's own wakeEmbedded (#10).
		beforeNotices := len(wb.notices.items)
		b.options.RevealPath = func(string) error { return os.ErrNotExist }
		a.options.RevealPath = b.options.RevealPath
		wb.clickTransferDock(hitSFTPTransferDockRowOpen.At(wb.transferDock.rows[0].entryID))
		deadline := time.Now().Add(time.Second)
		for b.revealBusy && time.Now().Before(deadline) {
			wb.wakeEmbedded()
			time.Sleep(time.Millisecond)
		}
		if b.revealBusy {
			t.Fatal("detached window wakeEmbedded did not drain revealResults and clear revealBusy")
		}
		if len(wb.notices.items) <= beforeNotices {
			t.Fatal("failed Reveal did not show notice in originating detached window")
		}

		// 2. Host privacy enabled on B masks A's entry in B's route and search (#8a).
		b.hostPrivacy = hostPrivacyState{enabled: true, maskName: true, maskAddress: true, maskUser: true}
		b.rebuildTransferCenter()
		e := &a.transfers.entries[0]
		wb.transferDock.query = strings.ToLower(e.server)
		wb.collectTransferDockEntries()
		if len(wb.transferDock.rows) != 0 || strings.Contains(wb.dockEntryShortRoute(e), e.server) {
			t.Fatalf("B privacy failed to mask A's host: route=%q rows=%d", wb.dockEntryShortRoute(e), len(wb.transferDock.rows))
		}
		wb.transferDock.query = ""
		wb.collectTransferDockEntries()

		// 3. Group.leave immediately drops departed sibling from rows/targets without waiting for repaint (#12).
		g.leave(a)
		if len(wb.transferDock.rows) != 0 || len(wb.transferDock.targets) != 0 {
			t.Fatalf("Group.leave did not scrub departed sibling immediately: rows=%d targets=%d",
				len(wb.transferDock.rows), len(wb.transferDock.targets))
		}
		if cap(wb.transferDock.rows) > 0 && wb.transferDock.rows[:1][0].state == a {
			t.Fatal("transferDock.rows backing array retained former group member")
		}

		// 4. sftpDownloadByHostDate with host privacy masks auto host directory in route & details (#8b).
		st, _, w, _, rt, _, dlDir := openSFTPWorkspaceFixture(t)
		useTestApplication(st, application)
		if !st.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach workspace")
		}
		st.hostPrivacy = hostPrivacyState{enabled: true, maskName: true, maskAddress: true, maskUser: true}
		st.sftpDownloadByHostDate = true
		rt.session.endpoint.Host = "address-hidden.example"
		st.downloadSFTPInto(rt.view, []sftpRow{*rt.view.rows[rowIndexOnSide(t, w, 1, "notes.txt")]}, dlDir, nil)
		waitSFTPWorkspace(t, st, func() bool { return len(st.transfers.entries) > 0 && st.transfers.active == 0 })
		dlEntry := &st.transfers.entries[0]
		if strings.Contains(w.dockEntryShortRoute(dlEntry), "address-hidden.example") {
			t.Fatalf("auto host dir leaked into dock short route: %q", w.dockEntryShortRoute(dlEntry))
		}
		win := openDetachedSFTPWorkspaceHeadless(t, st, w, 1180, 740, 1)
		w.clickTransferDock(hitSFTPTransferDockRow.At(dlEntry.id))
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < w.transferDock.details.fieldCount; i++ {
			if strings.Contains(w.transferDock.details.fields[i].value, "address-hidden.example") {
				t.Fatalf("auto host dir leaked into detail field[%d]: %q",
					i, w.transferDock.details.fields[i].value)
			}
		}
	})
}

func TestDetachedSFTPTransferDockPrivacyMasksFailedDownload(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	const hostname = "address-hidden.example"
	destination := filepath.Join(t.TempDir(), hostname, "2026-12-30", "notes.txt")
	rawError := (&os.PathError{Op: "open", Path: destination, Err: os.ErrPermission}).Error()
	entry := transferEntry{
		autoHostDir: hostname,
		snapshot: sftpclient.TransferSnapshot{
			State: sftpclient.TransferFailed, Operation: sftpclient.OperationDownload,
			Source: "/srv/notes.txt", Destination: destination, Error: rawError,
		},
	}
	report := &downloadReport{total: 1}
	item := downloadItem{report: report, autoHostDir: hostname}
	item.update(entry.snapshot, false)
	state.transfers.downloads.selected = report
	state.transfers.downloads.reviewing = true
	state.transfers.open = true
	w := &sftpWindow{owner: state}

	for _, masked := range []bool{true, false} {
		state.hostPrivacy = hostPrivacyState{enabled: masked, maskAddress: true}
		state.describeTransfer(&entry)
		var canvas gfx.Canvas
		var details transferDetails
		state.prepareTransferDetailBodyFor(&details, &canvas, &entry, gfx.Rect{Width: 1200, Height: 740})
		values := map[string]string{
			"footer":  w.dockEntryDetailStatus(&entry).text,
			"outcome": entry.outcome,
		}
		for _, field := range details.fields[:details.fieldCount] {
			if field.name == state.messages.Transfers.Error {
				values["details"] = field.value
			}
		}
		var failures gfx.Canvas
		state.Paint(&failures, gfx.Size{Width: 1400, Height: 900})
		if failure, ok := hitByID(&failures, hitDownloadFailure.At(0)); ok {
			values["download report"] = failure.Label
		}
		for _, name := range []string{"footer", "outcome", "details", "download report"} {
			value := values[name]
			if !strings.Contains(value, os.ErrPermission.Error()) ||
				strings.Contains(value, hostname) == masked ||
				strings.Contains(value, state.messages.Tools.HostPrivacyHiddenHost) != masked {
				t.Errorf("%s with masking=%t: %q", name, masked, value)
			}
		}
	}
	if entry.snapshot.Error != rawError || report.failures[0].reason != rawError {
		t.Fatal("privacy changed the stored transfer error")
	}
}
