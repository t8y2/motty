package workbench

import (
	"testing"

	"motty/internal/sftpclient"
)

// A conflict row offers skip, replace, resume and remove; the shared action
// column must leave room for all four instead of clipping the last one.
func TestTransferActionColumnFitsConflictRow(t *testing.T) {
	state := newTestState(t, Options{})
	owner := &sftpView{}
	conflict := transferEntry{id: 1, owner: owner, conflict: true,
		snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferFailed, Retryable: true}}
	want := 4*transferActionButton + 3*transferActionGap
	if got := state.transferEntryActionsWidth(&conflict, true, false); got != want {
		t.Fatalf("conflict row actions width = %.1f, want %.1f", got, want)
	}
	state.transfers.entries = []transferEntry{conflict}
	if got := state.transfers.actionsWidth; got != 0 {
		t.Fatalf("actions width cached before layout: %.1f", got)
	}
	if got := state.transferActionsColumnWidth(800); got != want {
		t.Fatalf("action column = %.1f, want %.1f", got, want)
	}
}

// Rows with fewer actions keep the three-button column so icon rows stay
// aligned with the rows that need it.
func TestTransferActionColumnKeepsIconRowsAligned(t *testing.T) {
	state := newTestState(t, Options{})
	owner := &sftpView{}
	active := transferEntry{id: 1, owner: owner,
		snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationUpload, State: sftpclient.TransferRunning}}
	done := transferEntry{id: 2, owner: owner,
		snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted, Destination: "/tmp/a"}}
	conflict := transferEntry{id: 3, owner: owner, conflict: true,
		snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferFailed, Retryable: true}}
	if got := state.transferEntryActionsWidth(&active, true, false); got != 2*transferActionButton+transferActionGap {
		t.Fatalf("running upload actions width = %.1f", got)
	}
	if got := state.transferEntryActionsWidth(&done, true, false); got != 2*transferActionButton+transferActionGap {
		t.Fatalf("finished download actions width = %.1f", got)
	}
	state.transfers.entries = []transferEntry{active, done, conflict}
	want := 4*transferActionButton + 3*transferActionGap
	if got := state.transferActionsColumnWidth(800); got != want {
		t.Fatalf("action column = %.1f, want %.1f shared by every row", got, want)
	}
}
