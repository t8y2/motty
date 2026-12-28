package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sftpclient"
)

func addDetachedTransferFixture(state *State, session *Session) *transferEntry {
	now := time.Now()
	center := &state.transfers
	center.entries = append(center.entries, transferEntry{
		id:      1,
		host:    transferHostFor(session),
		server:  session.Title,
		address: session.Address,
		snapshot: sftpclient.TransferSnapshot{
			ID:          1,
			Operation:   sftpclient.OperationDownload,
			State:       sftpclient.TransferRunning,
			Source:      "/srv/report.csv",
			Destination: `C:\downloads\report.csv`,
			BytesDone:   512,
			BytesTotal:  1024,
			StartedAt:   now,
			QueuedAt:    now,
			QueueOrder:  1,
			Retryable:   true,
		},
	})
	state.rebuildTransferCenter()
	return &center.entries[0]
}

func TestDetachedSFTPTransferCenterIsOwnedByFilesWindow(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, session, _, _ := openTestSFTP(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not open detached SFTP window")
		}
		entry := addDetachedTransferFixture(state, session)
		w := state.sftpWorkspace
		window, err := headless.Open(w.detachedConfig(980, 680, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer window.Close()

		if err := window.Frame(); err != nil {
			t.Fatal(err)
		}
		label := state.messages.Transfers.Title + " · " + state.transfers.badge
		if _, err := window.Locate(label); err != nil {
			t.Fatalf("detached titlebar has no transfer entry %q: %v", label, err)
		}
		if err := window.ClickLabel(label); err != nil {
			t.Fatalf("open transfer center from detached window: %v", err)
		}
		if !state.transfers.open || state.transfers.compact {
			t.Fatalf("center open=%t compact=%t, want the full center in the files window", state.transfers.open, state.transfers.compact)
		}
		if err := window.Frame(); err != nil {
			t.Fatal(err)
		}
		if !state.transfers.listBox.Valid() || !window.HasText(entry.title) {
			t.Fatalf("detached transfer center did not paint its record: list=%t title=%q rows=%d",
				state.transfers.listBox.Valid(), entry.title, len(state.transfers.rows))
		}

		var mainCanvas gfx.Canvas
		state.Paint(&mainCanvas, gfx.Size{Width: 1400, Height: 900})
		if _, leaked := mainCanvas.HitBounds(hitTransfersList); leaked {
			t.Fatal("main window painted a second transfer center while the files window owned it")
		}

		if err := window.ClickLabel(state.messages.Transfers.Close); err != nil {
			t.Fatalf("close transfer center from detached window: %v", err)
		}
		if state.transfers.open {
			t.Fatal("the detached titlebar entry did not toggle the transfer center closed")
		}
		if len(state.transfers.entries) != 1 {
			t.Fatal("closing the center discarded the shared transfer record")
		}
	})
}

func TestDetachedSFTPTransferCenterKeepsTasksAcrossWindowLifecycle(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, session, _, _ := openTestSFTP(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not open detached SFTP window")
		}
		addDetachedTransferFixture(state, session)
		state.transfers.open = true
		state.rebuildTransferCenter()

		state.closeDetachedSFTPWorkspace()
		if state.transfers.open {
			t.Fatal("closing the files window should dismiss its transfer presentation")
		}
		if len(state.transfers.entries) != 1 || !transferActive(state.transfers.entries[0].snapshot) {
			t.Fatal("closing the files window changed the shared transfer task")
		}

		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not reopen detached SFTP window")
		}
		if state.transfers.active != 1 || len(state.transfers.entries) != 1 {
			t.Fatal("reopening the files window did not recover the shared transfer task")
		}
		if state.transfers.open {
			t.Fatal("reopening the files window should not reopen an old presentation on its own")
		}

		if !state.clickTransferCenter(hitTransferCenter) {
			t.Fatal("main transfer entry was not handled while the files window was detached")
		}
		if !state.transfers.open || state.transfers.compact {
			t.Fatal("main transfer entry should open the center in the detached files window")
		}
		if !state.sftpWorkspaceDetached() {
			t.Fatal("main transfer entry docked or closed the files window")
		}

		state.dockSFTPWorkspaceToMain(false)
		if state.sftpWorkspaceDetached() {
			t.Fatal("could not dock files window back")
		}
		if !state.transfers.open {
			t.Fatal("docking the files window should keep an open center available in the main window")
		}
	})
}

func TestDetachedSFTPTransferCenterKeepsKeyboardAccessToItsPresentation(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, session, _, _ := openTestSFTP(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not open detached SFTP window")
		}
		addDetachedTransferFixture(state, session)
		state.transfers.open, state.transfers.compact = true, false
		state.rebuildTransferCenter()

		result := state.sftpWorkspace.key(gfx.KeyEvent{
			Target: hitSFTPDetachedTransfers,
			Key:    gfx.KeyEnter,
		})
		if !result.Handled || state.transfers.open {
			t.Fatalf("keyboard activation did not toggle the detached transfer center: result=%+v open=%t", result, state.transfers.open)
		}
	})
}
