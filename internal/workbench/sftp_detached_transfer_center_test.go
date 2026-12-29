package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
	"motty/internal/sftpclient"
)

func TestDetachedSFTPTransferCenterTitlebarAnchorAndWindowScopeUI(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach dual-pane SFTP workspace")
		}
		width, height := moduleSFTPWorkspace.defaultSize()
		win, err := headless.Open(w.detachedConfig(width, height, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer win.Close()

		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		if w.transfers.anchor.Width <= 0 || w.transfers.anchor.Height <= 0 {
			t.Fatalf("detached transfer titlebar anchor = %+v, want positive bounds", w.transfers.anchor)
		}
		if state.transfers.open || w.transfers.open {
			t.Fatalf("transfers open before click: main=%t detached=%t", state.transfers.open, w.transfers.open)
		}

		// Click the detached window titlebar button.
		cx := w.transfers.anchor.X + w.transfers.anchor.Width/2
		cy := w.transfers.anchor.Y + w.transfers.anchor.Height/2
		if err := win.Click(cx, cy); err != nil {
			t.Fatal(err)
		}
		if !w.transfers.open || w.transfers.compact {
			t.Fatalf("after titlebar click: open=%t compact=%t, want full center open", w.transfers.open, w.transfers.compact)
		}
		if state.transfers.open {
			t.Fatal("opening detached transfer center must not open main window transfer center")
		}
		if w.transfers.windowScope != transferScopeCurrentWindow {
			t.Fatalf("default detached windowScope = %v, want CurrentWindow", w.transfers.windowScope)
		}
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		currentScopeHit := paintedHit(t, win.Driver(), hitTransfersWindowScope.At(int(transferScopeCurrentWindow)))
		allScopeHit := paintedHit(t, win.Driver(), hitTransfersWindowScope.At(int(transferScopeAll)))
		if !currentScopeHit.Selected || allScopeHit.Selected {
			t.Fatalf("scope selection mismatch: current=%t all=%t", currentScopeHit.Selected, allScopeHit.Selected)
		}
		// Main window transfer center must not show the detached window scope toggle.
		state.transfers.open = true
		state.rebuildTransferCenter()
		mainCanvas, _ := paintedTexts(state)
		if hasHit(mainCanvas, hitTransfersWindowScope.At(int(transferScopeCurrentWindow))) {
			t.Fatal("main window transfer center should not declare window-scope toggle")
		}

		// Click "All" in the detached window header.
		clickPaintedHit(t, win.Driver(), hitTransfersWindowScope.At(int(transferScopeAll)))
		if w.transfers.windowScope != transferScopeAll {
			t.Fatalf("windowScope after clicking All = %v, want All", w.transfers.windowScope)
		}
		// Close detached center via close button without closing main window center.
		clickPaintedHit(t, win.Driver(), hitTransfersClose)
		if w.transfers.open {
			t.Fatal("detached transfer center did not close")
		}
		if !state.transfers.open {
			t.Fatal("closing detached transfer center closed the main window transfer center")
		}
	})
}

func TestDetachedSFTPTransferCenterOriginRouting(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, session, w, localTab, remoteTab, _, localDir := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach dual-pane SFTP workspace")
		}

		// Queue an upload from the detached dual-pane workspace: compact card opens ONLY in detached window.
		localTab.folder().selectRow(rowIndexOnSide(t, w, 0, "local.yml"), 0)
		w.markSideSelectionChanged(0)
		w.queueSelectionFromSide(0)
		if !w.transfers.open || !w.transfers.compact {
			t.Fatalf("detached transfer center after detached upload: open=%t compact=%t, want open+compact", w.transfers.open, w.transfers.compact)
		}
		if state.transfers.open {
			t.Fatal("detached workspace upload must not auto-open main window transfer center")
		}
		waitSFTPWorkspace(t, state, func() bool {
			return workspaceTransferCompleted(remoteTab.view, sftpclient.OperationUpload, "/home/test/local.yml")
		})
		if len(state.transfers.entries) != 1 || state.transfers.entries[0].origin != transferOriginSFTPWorkspace {
			t.Fatalf("entries = %+v, want 1 workspace-origin entry", state.transfers.entries)
		}

		// Dismiss detached compact card, then queue an upload from the main window's side files panel.
		w.transfers.close()
		mainFile := filepath.Join(localDir, "from-main.txt")
		if err := os.WriteFile(mainFile, []byte("from-main"), 0o600); err != nil {
			t.Fatal(err)
		}
		if id := state.queueSFTPUploadTo(session.files, mainFile, false, "/home/test"); id == 0 {
			t.Fatal("failed to queue main panel upload")
		}
		if !state.transfers.open || !state.transfers.compact {
			t.Fatalf("main transfer center after main upload: open=%t compact=%t, want open+compact", state.transfers.open, state.transfers.compact)
		}
		if w.transfers.open {
			t.Fatal("main window upload must not auto-open detached workspace transfer center")
		}
		waitSFTP(t, state, session, func(v *sftpView) bool {
			return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCompleted
		})
		if len(state.transfers.entries) != 2 {
			t.Fatalf("len(entries) = %d, want 2", len(state.transfers.entries))
		}
		if state.transfers.entries[1].origin != transferOriginMain {
			t.Fatalf("second entry origin = %v, want transferOriginMain", state.transfers.entries[1].origin)
		}
	})
}

func TestDetachedSFTPTransferCenterScopeFilteringAndSafeActions(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach dual-pane SFTP workspace")
		}

		hostMain := &transferHost{address: "main.example:22", label: "Main Server · main.example:22"}
		hostWorkspace := &transferHost{address: "files.example:22", label: "Files Server · files.example:22"}
		now := time.Now()
		state.transfers.entries = []transferEntry{
			{
				id:      1,
				origin:  transferOriginMain,
				host:    hostMain,
				server:  "Main Server",
				address: "main.example:22",
				snapshot: sftpclient.TransferSnapshot{
					ID:          1,
					Operation:   sftpclient.OperationUpload,
					Source:      "/tmp/main-done.txt",
					Destination: "/srv/main-done.txt",
					State:       sftpclient.TransferCompleted,
					FinishedAt:  now.Add(-time.Minute),
				},
			},
			{
				id:      2,
				origin:  transferOriginSFTPWorkspace,
				host:    hostWorkspace,
				server:  "Files Server",
				address: "files.example:22",
				snapshot: sftpclient.TransferSnapshot{
					ID:          2,
					Operation:   sftpclient.OperationDownload,
					Source:      "/srv/workspace-done.txt",
					Destination: "/tmp/workspace-done.txt",
					State:       sftpclient.TransferCompleted,
					FinishedAt:  now,
				},
			},
		}
		state.rebuildTransferCenter()

		// Main window always sees both entries.
		if state.transfers.count != 2 || len(state.transfers.compactRows) != 2 {
			t.Fatalf("main view count=%d compact=%d, want 2/2", state.transfers.count, len(state.transfers.compactRows))
		}

		// Detached window defaults to CurrentWindow: only sees workspace entry and workspace host.
		if w.transfers.windowScope != transferScopeCurrentWindow {
			t.Fatalf("windowScope = %v, want CurrentWindow", w.transfers.windowScope)
		}
		if w.transfers.count != 1 || len(w.transfers.compactRows) != 1 || len(w.transfers.hosts) != 1 || !sameTransferHost(w.transfers.hosts[0], hostWorkspace) {
			t.Fatalf("detached CurrentWindow count=%d compact=%d hosts=%d, want 1/1/1(workspace)",
				w.transfers.count, len(w.transfers.compactRows), len(w.transfers.hosts))
		}

		// Switch detached view to All windows: sees both entries and both hosts.
		w.transfers.open = true
		if !state.clickTransferCenterFor(&w.transfers, hitTransfersWindowScope.At(int(transferScopeAll))) {
			t.Fatal("clicking All scope was not handled")
		}
		if w.transfers.count != 2 || len(w.transfers.compactRows) != 2 || len(w.transfers.hosts) != 2 {
			t.Fatalf("detached All count=%d compact=%d hosts=%d, want 2/2/2",
				w.transfers.count, len(w.transfers.compactRows), len(w.transfers.hosts))
		}

		// Filter to main-only host under All, then switch back to CurrentWindow: stale host filter resets automatically.
		w.transfers.host = hostMain
		state.describeTransferView(&w.transfers)
		if w.transfers.count != 1 {
			t.Fatalf("filtered count under All = %d, want 1", w.transfers.count)
		}
		state.clickTransferCenterFor(&w.transfers, hitTransfersWindowScope.At(int(transferScopeCurrentWindow)))
		if w.transfers.host != nil {
			t.Fatalf("stale main-only host filter was not cleared on switch to CurrentWindow: %+v", w.transfers.host)
		}
		if w.transfers.count != 1 {
			t.Fatalf("CurrentWindow count after reset = %d, want 1", w.transfers.count)
		}

		// Clearing history while in CurrentWindow removes only the workspace record and preserves main window history.
		state.clickTransferCenterFor(&w.transfers, hitTransfersClear)
		if len(state.transfers.entries) != 1 || state.transfers.entries[0].id != 1 {
			t.Fatalf("entries after CurrentWindow clear = %+v, want main entry #1 preserved", state.transfers.entries)
		}
		if w.transfers.count != 0 || state.transfers.count != 1 {
			t.Fatalf("post-clear counts: detached=%d main=%d, want 0/1", w.transfers.count, state.transfers.count)
		}

		// Compact clear in CurrentWindow also respects the window scope.
		state.transfers.entries = append(state.transfers.entries, transferEntry{
			id:      3,
			origin:  transferOriginSFTPWorkspace,
			host:    hostWorkspace,
			server:  "Files Server",
			address: "files.example:22",
			snapshot: sftpclient.TransferSnapshot{
				ID:          3,
				Operation:   sftpclient.OperationDownload,
				Source:      "/srv/workspace-second.txt",
				Destination: "/tmp/workspace-second.txt",
				State:       sftpclient.TransferCompleted,
				FinishedAt:  now.Add(time.Second),
			},
		})
		state.rebuildTransferCenter()
		state.clickTransferCenterFor(&w.transfers, hitTransfersCompactClear)
		if len(state.transfers.entries) != 1 || state.transfers.entries[0].id != 1 {
			t.Fatalf("entries after CurrentWindow compact clear = %+v, want main entry #1 preserved", state.transfers.entries)
		}
	})
}

func TestDetachedSFTPTransferCenterHoverAndLifecycle(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)

		// Opening transfer center on docked SFTP tab carries over when detaching.
		state.activeSection = sectionSFTP
		state.transfers.open = true
		state.transfers.compact = false
		state.transfers.filter = transferFilterEnded
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach dual-pane SFTP workspace")
		}
		if state.transfers.open {
			t.Fatal("main transfer center stayed open after detaching from SFTP tab")
		}
		if !w.transfers.open || w.transfers.compact || w.transfers.filter != transferFilterEnded {
			t.Fatalf("detached transfer center did not inherit docked state: open=%t compact=%t filter=%d",
				w.transfers.open, w.transfers.compact, w.transfers.filter)
		}

		// Dock back preserves the open transfer center in the main window.
		state.dockSFTPWorkspaceToMain(true)
		if w.transfers.open {
			t.Fatal("detached transfer center stayed open after docking")
		}
		if !state.transfers.open || state.transfers.filter != transferFilterEnded {
			t.Fatalf("main transfer center did not preserve state on dock: open=%t filter=%d",
				state.transfers.open, state.transfers.filter)
		}

		// Re-detach while on terminal section: main transfer center remains untouched and independent.
		state.activeSection = sectionTerminal
		state.transfers.open = true
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not re-detach dual-pane SFTP workspace")
		}
		if !state.transfers.open {
			t.Fatal("main transfer center on terminal section should stay open when detaching SFTP workspace")
		}
		if w.transfers.open {
			t.Fatal("detached transfer center should start closed when detaching from terminal section")
		}

		// Hover preview in detached window opens independently and dismisses on Escape.
		width, height := moduleSFTPWorkspace.defaultSize()
		win, err := headless.Open(w.detachedConfig(width, height, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer win.Close()
		if err := win.Frame(); err != nil {
			t.Fatal(err)
		}
		cx := w.transfers.anchor.X + w.transfers.anchor.Width/2
		cy := w.transfers.anchor.Y + w.transfers.anchor.Height/2
		if err := win.Move(cx, cy); err != nil {
			t.Fatal(err)
		}
		if err := win.Advance(transferHoverOpenDelay + time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if !w.transfers.hoverOpen {
			t.Fatal("hovering detached titlebar transfer button did not open hover preview")
		}
		if err := win.Keys("escape"); err != nil {
			t.Fatal(err)
		}
		if w.transfers.hoverOpen {
			t.Fatal("Escape did not close detached hover preview")
		}

		// Closing detached window closes only detached view and keeps main transfer center open.
		w.transfers.open = true
		state.closeDetachedSFTPWorkspace()
		if w.transfers.open {
			t.Fatal("closing detached window left detached transfer center open")
		}
		if !state.transfers.open {
			t.Fatal("closing detached window must not close main window transfer center")
		}
	})
}
