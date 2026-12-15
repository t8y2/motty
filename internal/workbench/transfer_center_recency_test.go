package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

// A finishes a batch, B finishes one download, then A finishes another.
// Both servers use the same display name and the same file name.
func recentDownloads(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, Options{})
	center := &state.transfers
	hosts := [2]*transferHost{
		transferHostFor(&Session{Title: "web", Address: "a:22"}),
		transferHostFor(&Session{Title: "web", Address: "b:22"}),
	}
	at := time.Date(2026, 12, 15, 14, 0, 0, 0, time.Local)
	for i := range 102 {
		host := hosts[0]
		if i == 100 {
			host = hosts[1]
		}
		at = at.Add(time.Second)
		center.entries = append(center.entries, transferEntry{
			id: i + 1, host: host, server: "web", address: host.address,
			snapshot: sftpclient.TransferSnapshot{
				Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted,
				Source: "/srv/report.csv", Destination: "/downloads/" + host.address + "/report.csv",
				StartedAt: at.Add(-time.Second), FinishedAt: at,
			},
		})
	}
	center.open, center.compact = true, true
	state.rebuildTransferCenter()
	return state
}

func TestTransferCenterRecentAcrossHosts(t *testing.T) {
	state := recentDownloads(t)
	c := &state.transfers
	state.clickTransferCenter(hitTransfersExpand)
	if len(c.rows) != 103 || c.rows[0].entry != -1 || c.rows[0].group != transferFilterEnded {
		t.Fatalf("got %d rows, want one section and 102 downloads", len(c.rows))
	}
	for i, want := range []int{101, 100, 99} {
		if c.rows[i+1].entry != want || c.compactRows[i] != want {
			t.Fatalf("task %d: full=%d compact=%d want=%d", i, c.rows[i+1].entry, c.compactRows[i], want)
		}
	}

	// The oldest start can still be the most recent finish.
	a, b := &c.entries[101].snapshot, &c.entries[100].snapshot
	b.StartedAt = a.StartedAt.Add(-time.Hour)
	b.FinishedAt = a.FinishedAt.Add(time.Minute)
	state.describeTransferSummary()
	if c.rows[1].entry != 100 {
		t.Fatal("the last download to finish should lead the history")
	}

	a.State, b.State = sftpclient.TransferQueued, sftpclient.TransferQueued
	a.QueuedAt, b.QueuedAt = b.FinishedAt, b.FinishedAt
	a.QueueOrder, b.QueueOrder = 2, 1
	state.describeTransferSummary()
	if c.rows[1].entry != 100 || c.rows[2].entry != 101 {
		t.Fatal("waiting downloads should keep their queue order across hosts")
	}
}

func TestTransferCenterRowHost(t *testing.T) {
	state := recentDownloads(t)
	c := &state.transfers
	state.clickTransferCenter(hitTransfersExpand)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	for i, host := range []string{"web · a:22", "web · b:22"} {
		name := state.transferRowName(i + 1)
		if !strings.Contains(name, "report.csv") || !strings.Contains(name, host) || !containsCanvasText(&canvas, host) {
			t.Fatalf("archived download %d (%q) should name %q", i, name, host)
		}
	}

	revealed := make(chan string, 1)
	state.options.RevealPath = func(path string) error { revealed <- path; return nil }
	second := &c.entries[c.rows[2].entry]
	button, ok := hitByID(&canvas, hitTransfersReveal.At(second.id))
	if !ok {
		t.Fatal("missing Show in folder on the second download")
	}
	state.clickTransferCenter(button.ID)
	select {
	case path := <-revealed:
		if path != "/downloads/b:22/report.csv" {
			t.Fatalf("revealed %q instead of B's download", path)
		}
	case <-time.After(time.Second):
		t.Fatal("Show in folder did not open the download")
	}

	c.host = second.host
	state.describeTransferScope()
	state.clickTransferCenter(hitTransfersClear)
	if len(c.entries) != 101 || c.count != 0 {
		t.Fatalf("clearing B left %d total, %d visible", len(c.entries), c.count)
	}
}

func TestTransferCenterRowHostPrivacy(t *testing.T) {
	state := newTestState(t, Options{})
	state.transfers.entries = []transferEntry{{
		id: 1, server: "staging", address: "ops@192.0.2.1:22",
		snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted, Source: "/report.csv"},
	}}
	state.hostPrivacy.enabled, state.hostPrivacy.maskAddress = true, true
	for _, hideName := range []bool{false, true} {
		state.hostPrivacy.maskName = hideName
		state.clickTransferCenter(hitTransfersExpand)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
		want := "staging"
		if hideName {
			want = state.messages.Tools.HostPrivacyHiddenHost
		}
		button, ok := hitByID(&canvas, hitTransfersDetails.At(1))
		if !ok || !containsCanvasText(&canvas, want) || button.Label != "report.csv, "+want || state.transferRowName(1) != button.Label {
			t.Errorf("expected only %q as the host, got %q", want, button.Label)
		}
	}
}

func TestTransferCenterFinishedTime(t *testing.T) {
	state := newTestState(t, Options{})
	c := &state.transfers
	c.open = true
	midnight := time.Date(2026, 12, 15, 0, 0, 0, 0, time.Local)
	for i, delta := range []time.Duration{-time.Second, time.Second} {
		finish := midnight.Add(delta)
		c.entries = append(c.entries, transferEntry{id: i + 1, snapshot: sftpclient.TransferSnapshot{
			Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted, Source: "data.csv",
			StartedAt: finish.Add(-2 * time.Second), FinishedAt: finish.UTC(),
		}})
	}
	state.rebuildTransferCenter()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 600, Height: 700})
	if c.rows[1].entry != 1 || !containsCanvasText(&canvas, "12-15 00:00:01") || !containsCanvasText(&canvas, "12-14 23:59:59") {
		t.Fatal("history should show both local finish dates, latest first")
	}
	if status, ok := hitByID(&canvas, hitTransfersStatus.At(2)); !ok || !strings.Contains(status.Label, "2s") {
		t.Fatal("the finish time should accompany the original duration")
	}

	// A retry reuses the entry. Never display a previous attempt's finish
	// time or the fallback used to compute an ongoing transfer's duration.
	entry := &c.entries[1]
	for _, phase := range []sftpclient.TransferState{
		sftpclient.TransferFailed, sftpclient.TransferCanceled, sftpclient.TransferInterrupted,
	} {
		entry.snapshot.State = phase
		state.describeTransfer(entry)
		if entry.finishedText != "12-15 00:00:01" {
			t.Errorf("state %v: finish time %q", phase, entry.finishedText)
		}
	}
	entry.owner = &sftpView{}
	entry.snapshot.Retryable = true
	entry.snapshot.Error = sftpclient.ErrDestinationExists.Error()
	for _, phase := range []sftpclient.TransferState{
		sftpclient.TransferFailed, sftpclient.TransferQueued, sftpclient.TransferPaused, sftpclient.TransferRunning,
	} {
		entry.snapshot.State = phase
		state.describeTransfer(entry)
		if entry.finishedText != "" {
			t.Errorf("conflict or active transfer (%v) shows %q", phase, entry.finishedText)
		}
	}
	entry.snapshot.State = sftpclient.TransferCompleted
	entry.snapshot.FinishedAt = time.Time{}
	state.describeTransfer(entry)
	if entry.finishedText != "" {
		t.Fatalf("missing finish time was replaced by %q", entry.finishedText)
	}
}
