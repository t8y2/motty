package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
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
		if _, ok := hitByIDSnapshot(win.Snapshot().Hits, hitSFTPTransferDockFilter); !ok {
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

		// Stale target guard: mutate QueueOrder after capture and confirm resolveDockTarget rejects it.
		state.transfers.entries[1].snapshot.QueueOrder = 99
		if _, _, _, ok := w.resolveDockTarget(2, true); ok {
			t.Fatal("resolveDockTarget must reject stale attempt mismatch")
		}

		// Scoped clear ended: clears entry 1 (detached ended), keeps entry 2 (conflict) and entry 3 (main window).
		if !w.clickTransferDock(hitSFTPTransferDockClear) {
			t.Fatal("clear click was not handled")
		}
		var ids []int
		for _, e := range state.transfers.entries {
			if !e.removed {
				ids = append(ids, e.id)
			}
		}
		if len(ids) != 2 || ids[0] != 2 || ids[1] != 3 {
			t.Fatalf("remaining entries after scoped clear = %v, want [2 3]", ids)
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

		// 3. P1 #3: Enter on focused dock filter Select must NOT be swallowed by w.key; Enter on row delete button MUST work.
		selectRes := wB.key(gfx.KeyEvent{
			Key:    gfx.KeyEnter,
			Target: hitSFTPTransferDockFilter,
		})
		if selectRes.Handled {
			t.Fatal("Enter on dock filter Select should be left to Viva Select, not swallowed by w.key")
		}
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
