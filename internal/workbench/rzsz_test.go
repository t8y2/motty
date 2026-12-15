package workbench

import (
	"bytes"
	"io"
	"sync"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/zmodem"
)

// zrinit is the header lrzsz rz sends while it waits for a file.
const zrinit = "**\x18B0100000023be50\r\x8a\x11"

type collectBuffer struct {
	buf  *bytes.Buffer
	name *string
}

func (c *collectBuffer) Open(info zmodem.FileInfo) (io.WriteCloser, error) {
	*c.name = info.Name
	return nopBuf{c.buf}, nil
}

type nopBuf struct{ *bytes.Buffer }

func (nopBuf) Close() error { return nil }

func waitForRZSZReport(t *testing.T, mu *sync.Mutex, reports *[]gate.ProgressReport, match func(gate.ProgressReport) bool) gate.ProgressReport {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, report := range *reports {
			if match(report) {
				mu.Unlock()
				return report
			}
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("progress reports: %+v", *reports)
	return gate.ProgressReport{}
}

func waitRZSZ(t *testing.T, state *State, run func() error) {
	t.Helper()
	errCh := make(chan error, 1)
	go func() { errCh <- run() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		select {
		case err := <-errCh:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("timed out waiting for rz/sz")
}
