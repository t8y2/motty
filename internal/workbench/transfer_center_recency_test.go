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
