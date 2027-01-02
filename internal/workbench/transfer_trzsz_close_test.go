package workbench

import (
	"encoding/base64"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/vivaui/viva/app"
	"motty/internal/trzsz"
)

// Closing a tab while a download runs stops the transfer goroutine before the
// window aborts the engine, so the two never drive it at once (the race
// detector checks that), and the half-written file is removed.
func TestClosingATabDuringATrzszDownloadStopsTheLoopFirst(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	line := "#DATA:" + base64.StdEncoding.EncodeToString(encoder.EncodeAll(make([]byte, 64<<10), nil)) + "\n"
	encoder.Close()
	// The remote answers each step, then keeps one data line coming for every
	// acknowledgement: the engine stays busy until the tab closes.
	var step atomic.Int32
	shell.onWrite = func(p []byte) {
		for _, out := range strings.Split(string(p), "\n") {
			switch {
			case strings.HasPrefix(out, "#ACT:"):
				shell.say("#CFG:" + trzsz.EncodeText([]byte(`{"protocol":2}`)) + "\n#NUM:1\n")
			case strings.HasPrefix(out, "#SUCC:") && step.CompareAndSwap(0, 1):
				shell.say("#NAME:" + trzsz.EncodeText([]byte("big.bin")) + "\n")
			case strings.HasPrefix(out, "#SUCC:") && step.CompareAndSwap(1, 2):
				shell.say("#SIZE:1073741824\n")
			case strings.HasPrefix(out, "#SUCC:") && step.Load() >= 2:
				shell.say(line)
			}
		}
	}
	shell.say("\x1b[s::TRZSZ:TRANSFER:S:1.2.0:0000001234500:0\r\n")
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "data to arrive", func() bool {
		return session.transfer.loop != nil && session.transfer.progress.Done > 0
	})
	state.closeSession(session.ID)
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("closing the tab left %v behind", entries)
	}
}
