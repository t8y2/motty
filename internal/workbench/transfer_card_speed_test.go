package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"

	"motty/internal/sftpclient"
	"motty/internal/zmodem"
)

func TestTerminalTransferCardShowsLiveSpeed(t *testing.T) {
	for _, sending := range []bool{true, false} {
		t.Run(fmt.Sprintf("sending=%v", sending), func(t *testing.T) {
			state := newTestState(t, Options{})
			state.activeSection = sectionTerminal
			var now time.Duration
			state.options.Now = func() time.Duration { return now }
			state.sessions = []Session{{ID: 17, transfer: fileTransfer{phase: transferRunning, sending: sending,
				progress: zmodem.Progress{Name: "file.zip", Size: 100 << 20, Done: 8 << 20}}}}
			paint := func() *gfx.Canvas { return paintedCanvas(t, state) }
			rate := func(bytes int64) string {
				return fmt.Sprintf(state.messages.Tools.TransferSpeedFmt, formatBytes(bytes))
			}
			paint()
			now += time.Second
			progress := &state.sessions[0].transfer.progress
			progress.Done += 2 << 20
			canvas := paint()
			if count := transferCardTextCount(canvas, rate(2<<20)); count != 1 {
				t.Fatalf("rendered %d copies of %q, want one", count, rate(2<<20))
			}
			if _, ok := hitByID(canvas, hitTransferCancelFor.At(17)); !ok {
				t.Fatal("missing cancel control")
			}
			now += time.Second
			if transferCardTextCount(paint(), rate(0)) != 1 {
				t.Fatal("an idle transfer kept its previous rate")
			}
			progress.Name, progress.Files, progress.Done = "next.zip", 1, 0
			if transferCardTextCount(paint(), rate(0)) != 0 {
				t.Fatal("next file inherited the previous file's rate")
			}
			now += time.Second
			progress.Done = 1 << 20
			if transferCardTextCount(paint(), rate(1<<20)) != 1 {
				t.Fatal("the next file did not get an independent rate")
			}
		})
	}
}

func TestTransferCenterCompactCardShowsOnlyActiveCopySpeed(t *testing.T) {
	state := transferPreviewState(t)
	state.activeSection = sectionTerminal
	state.transfers.compact = true
	speed := state.transfers.entries[3].speed
	if speed == "" {
		t.Fatal("fixture missing speed")
	}
	if count := transferCardTextCount(paintedCanvas(t, state), speed); count != 1 {
		t.Fatalf("rendered %d copies of %q, want one active row only", count, speed)
	}
	entry := &state.transfers.entries[3]
	entry.snapshot.State = sftpclient.TransferPaused
	state.describeTransfer(entry)
	state.describeTransferSummary()
	if transferCardTextCount(paintedCanvas(t, state), speed) != 0 {
		t.Fatal("paused card displayed a stale rate")
	}
}

func transferCardTextCount(canvas *gfx.Canvas, want string) int {
	var n int
	for _, line := range canvas.Texts() {
		if line.Value == want {
			n++
		}
	}
	return n
}
