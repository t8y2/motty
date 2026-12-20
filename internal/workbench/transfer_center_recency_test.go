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
	// Reverse just the queue order so falling back to task IDs cannot pass.
	a.QueueOrder, b.QueueOrder = 1, 2
	state.describeTransferSummary()
	if c.rows[1].entry != 101 || c.rows[2].entry != 100 {
		t.Fatal("queue order should take precedence over task IDs")
	}
}

func TestCompactTransferHistoryCleanup(t *testing.T) {
	state := newTestState(t, Options{})
	center := &state.transfers
	center.entries = []transferEntry{
		{id: 1, snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferRunning}},
		{id: 2, snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferQueued}},
		{id: 3, snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferPaused}},
		{id: 4, snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferFailed}},
		{id: 5, snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferCompleted}},
		{id: 6, snapshot: sftpclient.TransferSnapshot{State: sftpclient.TransferFailed}},
	}
	center.open, center.compact = true, true
	center.filter = transferFilterRunning
	state.rebuildTransferCenter()
	// A pending overwrite is a failed snapshot with an unresolved decision.
	center.entries[3].conflict = true
	state.describeTransferSummary()
	if center.canClear() || center.ended != 2 {
		t.Fatal("the saved full-center filter should hide ended work only in the full center")
	}
	state.clickTransferCenter(hitTransfersRemove.At(5))
	if len(center.entries) != 5 || center.entries[4].id != 6 || len(center.compactRows) != 5 {
		t.Fatal("the compact row action should remove only the selected record")
	}
	state.clickTransferCenter(hitTransfersRemove.At(4))
	state.clickTransferCenter(hitTransfersCompactClear)
	if len(center.entries) != 4 || center.active != 3 || center.pending != 1 || center.ended != 0 {
		t.Fatal("compact clear should remove ended work across filters and retain the live queue and pending decision")
	}
	if center.filter != transferFilterRunning || len(center.compactRows) != 4 {
		t.Fatal("compact cleanup should refresh its own rows and preserve the full-center filter")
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
	hidden := state.messages.Tools.HostPrivacyHiddenHost
	host := Host{Address: "192.0.2.1", User: "ops", Port: 22}
	quick := Host{Address: "db.example.org", User: "ops", Port: 2222}
	quick.finish()
	for _, tc := range []struct {
		name, server                    string
		host                            Host
		maskName, maskAddress, maskUser bool
		want                            string
	}{
		{"address", "staging", host, false, true, false, "staging"},
		{"user", "staging", host, false, false, true, "staging"},
		{"name", "staging", host, true, false, false, hidden},
		{"unnamed", autoHostLabel(host), host, false, true, false, hidden},
		{"quick connect", quick.target, quick, false, true, false, hidden},
		{"numbered tab", quick.target + "-2", quick, false, true, false, hidden},
	} {
		state.transfers.entries = []transferEntry{{
			id: 1, server: tc.server, address: state.sessionAddress(tc.host),
			snapshot: sftpclient.TransferSnapshot{Operation: sftpclient.OperationDownload, State: sftpclient.TransferCompleted, Source: "/report.csv"},
		}}
		state.hostPrivacy = hostPrivacyState{enabled: true, maskName: tc.maskName, maskAddress: tc.maskAddress, maskUser: tc.maskUser}
		state.clickTransferCenter(hitTransfersExpand)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
		button, ok := hitByID(&canvas, hitTransfersDetails.At(1))
		if !ok || !containsCanvasText(&canvas, tc.want) || button.Label != "report.csv, "+tc.want || state.transferRowName(1) != button.Label {
			t.Errorf("%s: expected only %q as the host, got %q", tc.name, tc.want, button.Label)
		}
	}
}

func TestTransferCenterCopyHosts(t *testing.T) {
	state := newTestState(t, Options{})
	c := &state.transfers
	addCopy := func(op sftpclient.Operation, address string) {
		state.adoptTransfers([]transferEntry{{
			server: "web", address: address,
			sourceServer: "build", sourceAddress: "ops@src:22",
			snapshot: sftpclient.TransferSnapshot{Operation: op, State: sftpclient.TransferCompleted, Source: "/report.csv"},
		}})
	}
	addCopy(sftpclient.OperationRemoteCopy, "ops@a:22")
	state.clickTransferCenter(hitTransfersExpand)
	if got := c.entries[0].rowHost; got != "build → web" {
		t.Fatalf("unambiguous copy: %q", got)
	}

	// The second copy must disambiguate the first, already archived row too.
	addCopy(sftpclient.OperationDirectCopy, "ops@b:22")
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	for i, endpoint := range []string{"a:22", "b:22"} {
		button, ok := hitByID(&canvas, hitTransfersDetails.At(i+1))
		label := c.entries[i].rowHost
		if !ok || !strings.HasPrefix(label, "build → web") || !strings.Contains(label, endpoint) || !containsCanvasText(&canvas, label) || button.Label != "report.csv, "+label {
			t.Errorf("copy to %s has indistinct host label %q", endpoint, button.Label)
		}
	}
	c.entries[1].removed = true
	state.describeTransferSummary()
	if got := c.entries[0].rowHost; got != "build → web" {
		t.Errorf("removed copy still affects the label: %q", got)
	}

	// A closed source can also have a name derived from its address.
	state.hostPrivacy = hostPrivacyState{enabled: true, maskAddress: true}
	c.entries[1].removed = false
	c.entries[0].sourceServer = "src"
	c.entries[1].server = "b"
	state.rebuildTransferCenter()
	hidden := state.messages.Tools.HostPrivacyHiddenHost
	if c.entries[0].rowHost != hidden+" → web" || c.entries[1].rowHost != "build → "+hidden {
		t.Errorf("masked copies: %q, %q", c.entries[0].rowName, c.entries[1].rowName)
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
