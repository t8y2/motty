package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/sftpclient"
)

// blockingUploadRemote holds an upload's destination open until release
// closes, so the transfer stays running while the test looks at it.
type blockingUploadRemote struct {
	*workbenchSFTPRemote
	release chan struct{}
}

func (remote *blockingUploadRemote) OpenTransferFile(remotePath string, flags int) (sftpclient.TransferFile, error) {
	if flags != os.O_RDONLY {
		<-remote.release
	}
	return remote.workbenchSFTPRemote.OpenTransferFile(remotePath, flags)
}

// A drop's transfers first show in the corner notice. A running one can be
// paused or stopped there without opening the full center.
func TestCompactTransferNoticeStopsARunningUpload(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	blocking := &blockingUploadRemote{workbenchSFTPRemote: remote, release: make(chan struct{})}
	defer close(blocking.release)
	view.worker.Close()
	view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return blocking, nil }, nil)
	localPath := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(localPath, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{localPath}, nil }
	state.Click(hitSFTPUpload)
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferRunning
	})
	center := &state.transfers
	if !center.open || !center.compact || len(center.entries) != 1 {
		t.Fatalf("center open=%t compact=%t entries=%d, want the corner notice", center.open, center.compact, len(center.entries))
	}
	id := center.entries[0].id
	canvas, _ := paintedTexts(state)
	if !hasHit(canvas, hitTransfersPause.At(id)) || !hasHit(canvas, hitTransfersCancel.At(id)) {
		t.Fatal("the corner notice offers no pause or cancel for a running upload")
	}
	state.Click(hitTransfersCancel.At(id))
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCanceled
	})
	canvas, _ = paintedTexts(state)
	if hasHit(canvas, hitTransfersCancel.At(id)) {
		t.Fatal("a canceled upload still offers cancel")
	}
}

func TestCompactTransferNoticeRevealsCompletedDownload(t *testing.T) {
	destination := filepath.Join(t.TempDir(), "report.csv")
	revealed := make(chan string, 1)
	state := newTestState(t, Options{RevealPath: func(path string) error {
		revealed <- path
		return nil
	}})
	center := &state.transfers
	center.entries = []transferEntry{
		{id: 1, snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted, Destination: destination}},
		{id: 2, snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationUpload, State: sftpclient.TransferCompleted, Destination: "/srv/report.csv"}},
		{id: 3, snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationDownload, State: sftpclient.TransferFailed, Destination: destination}},
	}
	center.open, center.compact = true, true
	state.rebuildTransferCenter()

	canvas, _ := paintedTexts(state)
	button, ok := hitByID(canvas, hitTransfersReveal.At(1))
	if !ok {
		t.Fatal("the compact notice offers no Show in folder for a completed download")
	}
	if hasHit(canvas, hitTransfersReveal.At(2)) || hasHit(canvas, hitTransfersReveal.At(3)) {
		t.Fatal("the compact notice offers Show in folder for an upload or failed download")
	}
	state.Click(button.ID)
	select {
	case got := <-revealed:
		if got != destination {
			t.Fatalf("revealed %q, want %q", got, destination)
		}
	case <-time.After(time.Second):
		t.Fatal("Show in folder did not open the download")
	}
}
