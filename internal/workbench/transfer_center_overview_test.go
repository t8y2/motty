package workbench

import (
	"fmt"
	"testing"
	"time"

	"motty/internal/sftpclient"
)

func TestTransferCenterPausedOverviewKeepsStartedProgress(t *testing.T) {
	for _, tc := range []struct {
		name  string
		total int64
	}{
		{"known total", 100},
		{"unknown total", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, Options{})
			center := &state.transfers
			center.entries = []transferEntry{
				{id: 1, snapshot: sftpclient.TransferSnapshot{
					Operation: sftpclient.OperationUpload,
					State:     sftpclient.TransferRunning,
					StartedAt: time.Unix(1, 0),
					BytesDone: 50, BytesTotal: tc.total,
				}},
				{id: 2, snapshot: sftpclient.TransferSnapshot{
					Operation: sftpclient.OperationUpload,
					State:     sftpclient.TransferQueued,
				}},
			}
			state.rebuildTransferCenter()
			running := center.overview

			for index := range center.entries {
				center.entries[index].snapshot.State = sftpclient.TransferPaused
			}
			state.rebuildTransferCenter()

			paused := center.overview
			messages := state.messages.Transfers
			if want := fmt.Sprintf(messages.PausedCountFmt, len(center.entries)); !paused.paused || paused.title != want {
				t.Fatalf("paused overview = %+v, want all tasks counted as paused (%q)", paused, want)
			}
			if paused.amount != running.amount || paused.percent != running.percent || paused.fraction != running.fraction {
				t.Fatalf("paused progress = %+v, want to retain the running progress %+v", paused, running)
			}
		})
	}
}
