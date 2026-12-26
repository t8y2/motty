package workbench

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/sftpclient"
)

func awaitSFTPEvent[T any](t *testing.T, event <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-event:
		return value
	case <-time.After(waitBudget()):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// Hold a listing on the remote side so the UI can move or close its host.
func holdSFTPListing(t *testing.T, state *State, tab *sftpPaneTab) func() {
	t.Helper()
	if old := tab.view.worker; old != nil {
		old.Close()
		awaitSFTPEvent(t, old.Done(), "previous worker to stop")
	}
	reading, release := make(chan struct{}), make(chan struct{})
	remote := testSFTPRemote()
	remote.onRead = func(string) {
		remote.mu.Lock()
		remote.onRead = nil
		remote.mu.Unlock()
		close(reading)
		<-release
	}
	notify := state.notifyForView(&tab.session, tab.view)
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return remote, nil }, notify)
	tab.view.worker = worker
	resume := func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}
	t.Cleanup(func() {
		resume()
		worker.Close()
		awaitSFTPEvent(t, worker.Done(), "worker to stop")
	})
	state.listSFTP(tab.view, "/home/test/docs")
	awaitSFTPEvent(t, reading, "directory read")
	return resume
}

func TestSFTPWorkerWakeDuringHostClose(t *testing.T) {
	var wakes atomic.Int32
	woken := make(chan struct{}, 1)
	state := &State{}
	state.options.Invalidate = func() {
		wakes.Add(1)
		select {
		case woken <- struct{}{}:
		default:
		}
	}
	w := state.ensureSFTPWorkspace()
	w.detached = true
	tab := w.newRemotePaneTab(1, Session{}, true, 0, "")
	state.notifyFor(&tab.session)
	tab.session.relay.set(w.invalidate)
	resume := holdSFTPListing(t, state, tab)
	select {
	case <-woken:
	default:
	}
	// The worker publishes while the UI removes the host. The main window
	// still owns the workspace and must receive the listing's wake.
	resume()
	state.closeDetachedSFTPWorkspace()
	result := awaitSFTPEvent(t, tab.view.worker.Results(), "listing")
	awaitSFTPEvent(t, woken, "listing notification")
	if len(result.Entries) != 1 || result.Entries[0].Name != "guide.md" {
		t.Fatalf("listing after host close: entries=%v", result.Entries)
	}
	notify := state.notifyForView(&tab.session, tab.view)
	before := wakes.Load()
	notify()
	if wakes.Load() != before+1 {
		t.Fatal("one worker notification should wake the main window once")
	}
	state.closeSFTPWindows()
	before = wakes.Load()
	notify()
	if wakes.Load() != before {
		t.Fatal("a delayed worker notification woke the closed workspace")
	}
}

func TestSFTPWorkerWakeDuringShutdown(t *testing.T) {
	state, _, _, _, tab, _, _ := openSFTPWorkspaceFixture(t)
	resume := holdSFTPListing(t, state, tab)
	worker := tab.view.worker
	state.Close()
	resume()
	awaitSFTPEvent(t, worker.Done(), "shutdown during a listing")
	if !tab.closed || tab.view.worker != nil || state.sftpWorkspace != nil {
		t.Fatal("shutdown retained a live file tab")
	}
}

func TestSFTPWorkerWakeAfterRedetach(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _, _, tab, _, _ := openSFTPWorkspaceFixture(t)
		defer state.closeSFTPWindows()
		useTestApplication(state, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not detach workspace")
		}
		first := host.windows[len(host.windows)-1]
		closed := first.config.OnClosed
		first.config.OnClosed = nil // deliver the old host's close after reattachment
		resume := holdSFTPListing(t, state, tab)
		state.dockSFTPWorkspaceToMain(false)
		if !first.done || !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not move the listing to a new host")
		}
		current := host.windows[len(host.windows)-1]
		closed()
		if !state.sftpWorkspaceDetached() {
			t.Fatal("the old host's delayed close removed the new host")
		}
		// Bind the new host's real invalidator after the move. Only a fresh
		// wake can make Pump deliver the result; don't drive the main window.
		driver, err := app.NewDriver(current.config, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer driver.Close()
		resume()
		awaitSFTPEvent(t, driver.Wakes(), "new host to wake")
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if current.done || tab.view.busy || tab.view.path != "/home/test/docs" || len(tab.view.rows) != 1 || tab.view.rows[0].entry.Name != "guide.md" {
			t.Fatalf("live host lost the listing: closed=%v rows=%v", current.done, tab.view.rows)
		}
	})
}
