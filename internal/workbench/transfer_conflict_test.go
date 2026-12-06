package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func TestTransferConflictPromptIsFiniteAndScopedToItsConnection(t *testing.T) {
	for _, action := range []gfx.ID{hitTransferConflictReplaceAll, hitTransferConflictSkipAll, hitTransferConflictCancel} {
		t.Run(fmt.Sprint(action), func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			view, remote := bulkTestView(t, state)
			other, otherRemote := bulkTestView(t, state)
			id, target := bulkConflict(t, state, view, remote, "first", "old")
			second, secondPath := bulkConflict(t, state, view, remote, "second", "old")
			hidden, hiddenPath := bulkConflict(t, state, other, otherRemote, "hidden", "old")
			state.showTransferConflict(view)
			late, latePath := bulkConflict(t, state, view, remote, "late", "old")
			if state.transfers.open || len(view.conflictPrompt.targets) != 2 {
				t.Fatal("prompt opened full history or captured later tasks")
			}
			state.Click(action)
			phase, want := sftpclient.TransferCompleted, "hello world"
			if action == hitTransferConflictCancel {
				phase = sftpclient.TransferFailed
			}
			if action != hitTransferConflictReplaceAll {
				want = "old"
			}
			for _, id := range []uint64{id, second} {
				bulkAwait(t, state, view, id, phase)
			}
			bulkAwait(t, state, view, late, sftpclient.TransferFailed)
			bulkAwait(t, state, other, hidden, sftpclient.TransferFailed)
			for path, expected := range map[string]string{target: want, secondPath: want, latePath: "old", hiddenPath: "old"} {
				if contents, _ := os.ReadFile(path); string(contents) != expected {
					t.Fatalf("%s=%q, want %q", path, contents, expected)
				}
			}
			if action == hitTransferConflictCancel && len(view.conflictPrompt.targets) != 0 {
				t.Fatal("canceled prompt remains open")
			}
			if action != hitTransferConflictCancel && (len(view.conflictPrompt.targets) != 1 || view.conflictPrompt.targets[0].id != late) {
				t.Fatal("later conflicts did not receive a separate prompt")
			}
		})
	}
}

func TestTransferConflictReplaceHandlesOneFileWithoutASecondConfirmation(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	view, remote := bulkTestView(t, state)
	id, target := bulkConflict(t, state, view, remote, "first", "old")
	second, secondPath := bulkConflict(t, state, view, remote, "second", "old")
	state.showTransferConflict(view)
	state.Click(hitTransferConflictReplace)
	bulkAwait(t, state, view, id, sftpclient.TransferCompleted)
	bulkAwait(t, state, view, second, sftpclient.TransferFailed)
	if contents, _ := os.ReadFile(target); string(contents) != "hello world" {
		t.Fatal("one-click replacement failed")
	}
	if contents, _ := os.ReadFile(secondPath); string(contents) != "old" {
		t.Fatal("single replace overwrote the next file")
	}
	if len(view.conflictPrompt.targets) != 1 || len(state.transfers.batch.targets) != 0 {
		t.Fatal("single replace opened another confirmation or lost the next conflict")
	}
	state.Click(hitTransferConflictReplace)
	bulkAwait(t, state, view, second, sftpclient.TransferCompleted)
}

func TestTransferConflictWaitsForAnotherConnectionsFileDialog(t *testing.T) {
	for _, surface := range []string{"panel", "tab"} {
		t.Run(surface, func(t *testing.T) {
			var state *State
			var active *sftpView
			if surface == "tab" {
				s, _, w, _, _ := openSFTPTabFixture(t)
				state, active = s, w.view
			} else {
				s, session, _, _ := openTestSFTP(t)
				state, active = s, session.files
			}
			background, remote := bulkTestView(t, state)
			bulkConflict(t, state, background, remote, "background", "old")
			state.showTransferConflict(background)
			state.openSFTPDialog(active, sftpDialogCreateDirectory)
			if state.transferConflictView() != nil {
				t.Fatal("a background conflict interrupted the active connection's dialog")
			}
			state.closeSFTPDialog(active)
			if state.transferConflictView() != background {
				t.Fatal("the background conflict was lost while waiting for the dialog")
			}
		})
	}
}

func TestTransferConflictBlocksSFTPWindowBackgroundInteraction(t *testing.T) {
	state, _, w, remote, _ := openSFTPTabFixture(t)
	bulkConflict(t, state, w.view, remote, "exists", "old")
	state.showTransferConflict(w.view)
	if !w.transferConflictOpen() || !w.listBlocked() || w.queueDetailsAllowed() {
		t.Fatal("an open conflict prompt did not block background file-window interactions")
	}
	w.click(hitTransferConflictCancel)
	if w.transferConflictOpen() || w.listBlocked() || !w.queueDetailsAllowed() {
		t.Fatal("canceling the conflict prompt left the file window blocked")
	}
}

func TestNonRetryableConflictSettlesTerminalUploadAndCountsAsFailed(t *testing.T) {
	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	view, _ := bulkTestView(t, state)
	snapshot := sftpclient.TransferSnapshot{
		ID:        99,
		Operation: sftpclient.OperationUpload,
		State:     sftpclient.TransferFailed,
		Retryable: false,
		Source:    "/tmp/exists.txt",
		Error:     sftpclient.ErrDestinationExists.Error(),
	}
	view.transfers = []sftpclient.TransferSnapshot{snapshot}
	state.terminalUploads = []terminalUploadBatch{{view: view, total: 1, pending: map[uint64]struct{}{snapshot.ID: {}}}}
	state.settleTerminalUploads(view)
	if len(state.terminalUploads) != 0 {
		t.Fatal("a non-retryable conflict hung terminal upload settlement")
	}

	// An orphaned conflict entry (no live owner) must classify consistently as Failed.
	orphan := transferEntry{
		id: 1,
		snapshot: sftpclient.TransferSnapshot{
			ID:        100,
			Operation: sftpclient.OperationUpload,
			State:     sftpclient.TransferFailed,
			Retryable: true,
			Source:    "/tmp/orphan.txt",
			Error:     sftpclient.ErrDestinationExists.Error(),
		},
	}
	state.describeTransfer(&orphan)
	state.transfers.entries = []transferEntry{orphan}
	state.describeTransferSummary()
	if state.transfers.pending != 0 || state.transfers.failed != 1 ||
		len(state.transfers.groups[transferFilterPending].members) != 0 ||
		len(state.transfers.groups[transferFilterFailed].members) != 1 {
		t.Fatalf("orphaned conflict misclassified: pending=%d failed=%d pendingGroup=%d failedGroup=%d",
			state.transfers.pending, state.transfers.failed,
			len(state.transfers.groups[transferFilterPending].members),
			len(state.transfers.groups[transferFilterFailed].members))
	}
}

type gatedStatRemote struct {
	*workbenchSFTPRemote
	gateMu    sync.Mutex
	gatePaths map[string]chan struct{}
}

func (r *gatedStatRemote) setGate(ch chan struct{}, targets ...string) {
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	if r.gatePaths == nil {
		r.gatePaths = make(map[string]chan struct{}, len(targets))
	}
	for _, target := range targets {
		r.gatePaths[target] = ch
	}
}

func (r *gatedStatRemote) waitGate(target string) {
	r.gateMu.Lock()
	ch := r.gatePaths[target]
	r.gateMu.Unlock()
	if ch != nil {
		<-ch
	}
}

func (r *gatedStatRemote) Stat(target string) (os.FileInfo, error) {
	r.waitGate(target)
	return r.workbenchSFTPRemote.Stat(target)
}

func (r *gatedStatRemote) Lstat(target string) (os.FileInfo, error) {
	r.waitGate(target)
	return r.workbenchSFTPRemote.Lstat(target)
}

func openGatedUploadConflictFixture(t *testing.T, names ...string) (*State, *Session, *workbenchSFTPRemote, *gatedStatRemote, map[string]string) {
	t.Helper()
	state, _, fake, _ := liveSession(t)
	base := &workbenchSFTPRemote{
		cwd:     "/home/test",
		entries: map[string][]os.FileInfo{"/home/test": {}},
		files:   map[string][]byte{},
	}
	dir := t.TempDir()
	locals := make(map[string]string, len(names))
	for _, name := range names {
		remotePath := "/home/test/" + name
		bulkSource(base, remotePath, "old")
		localPath := filepath.Join(dir, name)
		if err := os.WriteFile(localPath, []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
		locals[name] = localPath
	}
	gated := &gatedStatRemote{workbenchSFTPRemote: base}
	fake.mu.Lock()
	fake.sftp = gated
	fake.mu.Unlock()
	state.Click(hitSFTPOpen)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == len(names) })
	t.Cleanup(func() { state.closeSFTP(session) })
	return state, session, base, gated, locals
}

func transferIDByDestination(view *sftpView, destination string) uint64 {
	for _, s := range view.transfers {
		if s.Destination == destination {
			return s.ID
		}
	}
	return 0
}

func TestTransferConflictReplaceAllCoversAlreadyQueuedConflictsArrivingBeforeClick(t *testing.T) {
	state, session, base, gated, locals := openGatedUploadConflictFixture(t, "first.txt", "second.txt")
	gate := make(chan struct{})
	gated.setGate(gate, "/home/test/second.txt")

	view := session.files
	state.queuePickedSFTPUploads(view, []string{locals["first.txt"], locals["second.txt"]}, nil, false)
	firstID := transferIDByDestination(view, "/home/test/first.txt")
	secondID := transferIDByDestination(view, "/home/test/second.txt")
	if firstID == 0 || secondID == 0 {
		t.Fatalf("uploads were not queued: first=%d second=%d", firstID, secondID)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return len(v.conflictPrompt.targets) == 1 })

	close(gate)
	bulkAwait(t, state, view, secondID, sftpclient.TransferFailed)
	waitSFTP(t, state, session, func(v *sftpView) bool { return len(v.conflictPrompt.targets) == 2 })

	state.Click(hitTransferConflictReplaceAll)
	bulkAwait(t, state, view, firstID, sftpclient.TransferCompleted)
	bulkAwait(t, state, view, secondID, sftpclient.TransferCompleted)
	state.Wake()

	if len(view.conflictPrompt.targets) != 0 {
		t.Fatalf("unexpected second conflict prompt after ReplaceAll: %d targets", len(view.conflictPrompt.targets))
	}
	base.mu.Lock()
	defer base.mu.Unlock()
	for _, name := range []string{"first.txt", "second.txt"} {
		if got := string(base.files["/home/test/"+name]); got != "new" {
			t.Fatalf("%s=%q, want %q", name, got, "new")
		}
	}
}

func TestTransferConflictBulkChoiceCoversAlreadyQueuedConflictsArrivingAfterClick(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action gfx.ID
		want   string
	}{
		{name: "replace-all", action: hitTransferConflictReplaceAll, want: "new"},
		{name: "skip-all", action: hitTransferConflictSkipAll, want: "old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, base, gated, locals := openGatedUploadConflictFixture(t, "first.txt", "second.txt", "late.txt")
			gate := make(chan struct{})
			gated.setGate(gate, "/home/test/second.txt")

			view := session.files
			state.queuePickedSFTPUploads(view, []string{locals["first.txt"], locals["second.txt"]}, nil, false)
			firstID := transferIDByDestination(view, "/home/test/first.txt")
			secondID := transferIDByDestination(view, "/home/test/second.txt")
			if firstID == 0 || secondID == 0 {
				t.Fatalf("uploads were not queued: first=%d second=%d", firstID, secondID)
			}
			waitSFTP(t, state, session, func(v *sftpView) bool { return len(v.conflictPrompt.targets) == 1 })

			// Click ReplaceAll/SkipAll while second.txt is still in-flight (gated).
			state.Click(tc.action)
			// Enqueue a brand-new task after the prompt was answered; it must NOT inherit the choice.
			lateID := state.queueSFTPUploadTo(view, locals["late.txt"], false, "/home/test")
			if lateID == 0 {
				t.Fatal("late upload was not queued")
			}
			close(gate)

			deadline := time.Now().Add(waitBudget())
			for time.Now().Before(deadline) {
				state.Wake()
				var firstDone, secondDone, lateFailed bool
				for _, s := range view.transfers {
					switch s.ID {
					case firstID:
						firstDone = s.State == sftpclient.TransferCompleted
					case secondID:
						secondDone = s.State == sftpclient.TransferCompleted
					case lateID:
						lateFailed = s.State == sftpclient.TransferFailed && s.Retryable
					}
				}
				if firstDone && secondDone && lateFailed && len(view.conflictPrompt.targets) == 1 {
					break
				}
				time.Sleep(time.Millisecond)
			}

			if len(view.conflictPrompt.targets) != 1 || view.conflictPrompt.targets[0].id != lateID {
				t.Fatalf("conflictPrompt targets = %+v, want only lateID=%d", view.conflictPrompt.targets, lateID)
			}
			base.mu.Lock()
			defer base.mu.Unlock()
			for _, name := range []string{"first.txt", "second.txt"} {
				if got := string(base.files["/home/test/"+name]); got != tc.want {
					t.Fatalf("%s=%q, want %q", name, got, tc.want)
				}
			}
			if got := string(base.files["/home/test/late.txt"]); got != "old" {
				t.Fatalf("late.txt=%q, want %q (must not inherit earlier prompt)", got, "old")
			}
		})
	}
}

func TestTransferConflictUploadBulkChoiceDoesNotAffectInFlightDownloadOrOtherBatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action gfx.ID
		want   string
	}{
		{name: "replace-all", action: hitTransferConflictReplaceAll, want: "new"},
		{name: "skip-all", action: hitTransferConflictSkipAll, want: "old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, base, gated, locals := openGatedUploadConflictFixture(t, "first.txt", "second.txt", "other.txt", "download.txt")
			bulkSource(base, "/home/test/download.txt", "remote-new")
			downloadTarget := filepath.Join(t.TempDir(), "download.txt")
			if err := os.WriteFile(downloadTarget, []byte("local-old"), 0o600); err != nil {
				t.Fatal(err)
			}

			gate := make(chan struct{})
			gated.setGate(gate, "/home/test/second.txt", "/home/test/other.txt", "/home/test/download.txt")

			view := session.files
			// Queue an originating upload batch (first.txt + second.txt), a separate upload batch (other.txt),
			// and an unrelated download (download.txt) before the first conflict prompt opens.
			state.queuePickedSFTPUploads(view, []string{locals["first.txt"], locals["second.txt"]}, nil, false)
			firstID := transferIDByDestination(view, "/home/test/first.txt")
			secondID := transferIDByDestination(view, "/home/test/second.txt")
			otherID := state.queueSFTPUploadTo(view, locals["other.txt"], false, "/home/test")
			downloadID, ok := view.worker.QueueDownload("/home/test/download.txt", downloadTarget, false, sftpclient.ExistingFail)
			if firstID == 0 || secondID == 0 || otherID == 0 || !ok {
				t.Fatalf("transfers were not queued: first=%d second=%d other=%d download=%d ok=%t", firstID, secondID, otherID, downloadID, ok)
			}
			state.refreshSFTPTransfers(view)

			waitSFTP(t, state, session, func(v *sftpView) bool { return len(v.conflictPrompt.targets) == 1 })
			state.Click(tc.action)
			close(gate)

			deadline := time.Now().Add(waitBudget())
			for time.Now().Before(deadline) {
				state.Wake()
				var firstDone, secondDone, otherFailed, downloadFailed bool
				for _, s := range view.transfers {
					switch s.ID {
					case firstID:
						firstDone = s.State == sftpclient.TransferCompleted
					case secondID:
						secondDone = s.State == sftpclient.TransferCompleted
					case otherID:
						otherFailed = s.State == sftpclient.TransferFailed && s.Retryable
					case downloadID:
						downloadFailed = s.State == sftpclient.TransferFailed && s.Retryable
					}
				}
				if firstDone && secondDone && otherFailed && downloadFailed && len(view.conflictPrompt.targets) > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}

			if len(view.conflictPrompt.targets) == 0 {
				t.Fatal("unrelated in-flight conflicts did not receive their own prompt")
			}
			for _, target := range view.conflictPrompt.targets {
				if target.id == firstID || target.id == secondID {
					t.Fatalf("resolved originating batch transfer %d reappeared in prompt", target.id)
				}
			}
			if got, err := os.ReadFile(downloadTarget); err != nil || string(got) != "local-old" {
				t.Fatalf("downloadTarget=%q (err=%v), want %q (upload choice must not overwrite local file)", got, err, "local-old")
			}
			base.mu.Lock()
			defer base.mu.Unlock()
			for _, name := range []string{"first.txt", "second.txt"} {
				if got := string(base.files["/home/test/"+name]); got != tc.want {
					t.Fatalf("%s=%q, want %q", name, got, tc.want)
				}
			}
			if got := string(base.files["/home/test/other.txt"]); got != "old" {
				t.Fatalf("other.txt=%q, want %q (separate upload batch must not inherit choice)", got, "old")
			}
		})
	}
}
