package workbench

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/sftpclient"
)

// revealCenterState opens the full Transfer Center with one completed download
// whose Show in folder action calls reveal.
func revealCenterState(t *testing.T, reveal func(string) error) (*State, *app.Driver, string) {
	t.Helper()
	state := newTestState(t, Options{})
	state.options.RevealPath = reveal
	destination := filepath.Join(t.TempDir(), "report.csv")
	state.transfers.entries = []transferEntry{{
		id: 1,
		snapshot: sftpclient.TransferSnapshot{
			Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted,
			Source: "/srv/report.csv", Destination: destination,
		},
	}}
	state.transfers.open, state.transfers.compact = true, false
	state.rebuildTransferCenter()
	driver := modalEventDriverSize(t, state, 1280, 800)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	return state, driver, destination
}

func revealButtonPoint(t *testing.T, driver *app.Driver) (float32, float32) {
	t.Helper()
	button := paintedHit(t, driver, hitTransfersReveal.At(1))
	return button.Bounds.X + button.Bounds.Width/2, button.Bounds.Y + button.Bounds.Height/2
}

// Clicking Show in folder must not open the transfer details card. The click
// disables the button while the file manager starts; the pointer over that
// disabled button must not count as hovering the row behind it.
func TestTransferCenterRevealDoesNotOpenDetails(t *testing.T) {
	revealed := make(chan string, 1)
	release := make(chan struct{})
	state, driver, destination := revealCenterState(t, func(path string) error {
		revealed <- path
		<-release
		return nil
	})
	defer close(release)
	x, y := revealButtonPoint(t, driver)
	if err := driver.Click(x, y); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-revealed:
		if got != destination {
			t.Fatalf("revealed %q, want %q", got, destination)
		}
	case <-time.After(time.Second):
		t.Fatal("Show in folder did not start")
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if button := paintedHit(t, driver, hitTransfersReveal.At(1)); !button.Disabled {
		t.Fatal("the reveal button should be disabled while the reveal is in flight")
	}
	// Launching the file manager on Windows can outlast the hover preview delay.
	if err := driver.Advance(transferDetailDelay + 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if state.transfers.details.open || state.transfers.details.showing != 0 || state.transfers.details.pinned != 0 {
		t.Fatalf("Show in folder opened the transfer details: open=%v showing=%d pinned=%d",
			state.transfers.details.open, state.transfers.details.showing, state.transfers.details.pinned)
	}
}

// Ordinary clicks on the row name still pin the details card, and a double
// click still opens it.
func TestTransferCenterRowClickStillOpensDetails(t *testing.T) {
	state, driver, _ := revealCenterState(t, func(string) error { return nil })
	name := paintedHit(t, driver, hitTransfersDetails.At(1))
	x, y := name.Bounds.X+name.Bounds.Width/2, name.Bounds.Y+name.Bounds.Height/2
	if err := driver.Click(x, y); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if !state.transfers.details.open || state.transfers.details.pinned != 1 {
		t.Fatalf("clicking the row name did not pin the details: open=%v pinned=%d",
			state.transfers.details.open, state.transfers.details.pinned)
	}

	state, driver, _ = revealCenterState(t, func(string) error { return nil })
	name = paintedHit(t, driver, hitTransfersDetails.At(1))
	x, y = name.Bounds.X+name.Bounds.Width/2, name.Bounds.Y+name.Bounds.Height/2
	if err := driver.DoubleClick(x, y); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if !state.transfers.details.open || state.transfers.details.pinned != 1 {
		t.Fatalf("double clicking the row name did not open the details: open=%v pinned=%d",
			state.transfers.details.open, state.transfers.details.pinned)
	}
}

// Clicking Show in folder while the hover details are showing reveals the file
// and lets the details close; the disabled button must not reopen them.
func TestTransferCenterRevealWhileDetailsHovering(t *testing.T) {
	revealed := make(chan string, 1)
	release := make(chan struct{})
	state, driver, _ := revealCenterState(t, func(path string) error {
		revealed <- path
		<-release
		return nil
	})
	defer close(release)
	name := paintedHit(t, driver, hitTransfersDetails.At(1))
	if err := driver.Move(name.Bounds.X+name.Bounds.Width/2, name.Bounds.Y+name.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Advance(transferDetailDelay + 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !state.transfers.details.open || state.transfers.details.showing != 1 {
		t.Fatalf("setup: hovering the row did not show the details: open=%v showing=%d",
			state.transfers.details.open, state.transfers.details.showing)
	}
	x, y := revealButtonPoint(t, driver)
	if err := driver.Click(x, y); err != nil {
		t.Fatal(err)
	}
	select {
	case <-revealed:
	case <-time.After(time.Second):
		t.Fatal("Show in folder did not start")
	}
	if err := driver.Advance(transferDetailDelay + 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if state.transfers.details.open || state.transfers.details.showing != 0 {
		t.Fatalf("Show in folder reopened the details: open=%v showing=%d",
			state.transfers.details.open, state.transfers.details.showing)
	}
}

// Clicking Show in folder while the details card is pinned still reveals the
// file, and the disabled button does not reopen a hover preview after the
// popover's usual outside press dismissed the pinned card.
func TestTransferCenterRevealWhileDetailsPinned(t *testing.T) {
	revealed := make(chan string, 1)
	release := make(chan struct{})
	state, driver, _ := revealCenterState(t, func(path string) error {
		revealed <- path
		<-release
		return nil
	})
	defer close(release)
	name := paintedHit(t, driver, hitTransfersDetails.At(1))
	if err := driver.Click(name.Bounds.X+name.Bounds.Width/2, name.Bounds.Y+name.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if !state.transfers.details.open || state.transfers.details.pinned != 1 {
		t.Fatalf("setup: details not pinned: open=%v pinned=%d", state.transfers.details.open, state.transfers.details.pinned)
	}
	x, y := revealButtonPoint(t, driver)
	if err := driver.Click(x, y); err != nil {
		t.Fatal(err)
	}
	select {
	case <-revealed:
	case <-time.After(time.Second):
		t.Fatal("Show in folder did not start")
	}
	if err := driver.Advance(transferDetailDelay + 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if state.transfers.details.open || state.transfers.details.showing != 0 {
		t.Fatalf("Show in folder reopened the details: open=%v showing=%d",
			state.transfers.details.open, state.transfers.details.showing)
	}
}

// The detached window's transfer dock shares the row hover preview and the
// Show in folder button: clicking it must not open the details either.
func TestDetachedTransferDockRevealDoesNotOpenDetails(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach SFTP workspace")
		}
		revealed := make(chan string, 1)
		release := make(chan struct{})
		defer close(release)
		state.options.RevealPath = func(path string) error {
			revealed <- path
			<-release
			return nil
		}
		destination := filepath.Join(t.TempDir(), "report.csv")
		state.transfers.entries = []transferEntry{{
			id: 1, originWindow: w,
			snapshot: sftpclient.TransferSnapshot{
				ID: 1, Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted,
				Source: "/srv/report.csv", Destination: destination,
			},
		}}
		state.rebuildTransferCenter()
		w.collectTransferDockEntries()
		if len(w.transferDock.rows) != 1 {
			t.Fatalf("dock rows = %d, want 1", len(w.transferDock.rows))
		}
		win := openDetachedSFTPWorkspaceHeadless(t, state, w, 1180, 740, 1)
		button, ok := hitByIDSnapshot(win.Snapshot().Hits, hitSFTPTransferDockRowOpen.At(1))
		if !ok {
			t.Fatal("missing Show in folder in the detached dock")
		}
		if err := win.Click(button.Bounds.X+button.Bounds.Width/2, button.Bounds.Y+button.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-revealed:
			if got != destination {
				t.Fatalf("revealed %q, want %q", got, destination)
			}
		case <-time.After(time.Second):
			t.Fatal("Show in folder did not start in the detached dock")
		}
		if err := win.Wait(transferDetailDelay + 50*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		d := &w.transferDock.details
		if d.open || d.showing != 0 || d.pinned != 0 {
			t.Fatalf("Show in folder opened the dock details: open=%v showing=%d pinned=%d", d.open, d.showing, d.pinned)
		}
	})
}
