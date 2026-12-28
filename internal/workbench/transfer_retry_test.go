package workbench

import (
	"errors"
	"os"
	"sync/atomic"
	"testing"

	"motty/internal/sftpclient"
)

type copySourceCloseError struct {
	*workbenchSFTPRemote
	err error
}

func (source copySourceCloseError) Close() error {
	return errors.Join(source.workbenchSFTPRemote.Close(), source.err)
}

// A real close error (unlike a clean subsystem EOF) can fail the parent
// after all its files arrived. Retry must ask before overwriting that data.
// Exercise both retry buttons through the window, including the popover
// beneath the confirmation dialog.
func TestTransferCenterRemoteCopyRetry(t *testing.T) {
	for _, tc := range []struct {
		name          string
		bulk, replace bool
	}{
		{name: "cancel"},
		{name: "replace", replace: true},
		{name: "retry failed and replace", bulk: true, replace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, _, dest := openTestSFTP(t)
			const dir = "/home/test/target"
			dest.mu.Lock()
			dest.entries[dir] = nil
			dest.mu.Unlock()

			var attempts atomic.Int32
			closeErr := errors.New("source close failed")
			source := remoteCopySource{open: func() (sftpclient.Remote, error) {
				r := testSFTPRemote()
				if attempts.Add(1) == 1 {
					return copySourceCloseError{r, closeErr}, nil
				}
				r.files["/home/test/docs/guide.md"] = []byte("second\n")
				return r, nil
			}}
			entries := []sftpclient.Entry{{Name: "docs", Mode: os.ModeDir | 0o755}}
			if n, _ := state.queueStreamedCopies(session.files, source, "/home/test", dir, entries); n != 1 {
				t.Fatal("folder copy not queued")
			}
			c := &state.transfers
			waitSFTP(t, state, session, func(*sftpView) bool { return c.failed == 1 })
			if len(c.entries) != 1 || c.retryCount != 1 {
				t.Fatalf("one failed task: entries=%d retryable=%d", len(c.entries), c.retryCount)
			}
			entry := c.entries[0]
			file, ok := entry.snapshot.Files.At(0)
			if !ok || file.State != sftpclient.TransferCompleted || entry.snapshot.Error != closeErr.Error() {
				t.Fatalf("file=%+v task error=%q", file, entry.snapshot.Error)
			}
			driver := modalEventDriverSize(t, state, 1400, 900)
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			clickPaintedHit(t, driver, hitTransfersExpand)
			retry := hitTransfersRetry.At(entry.id)
			if tc.bulk {
				retry = hitTransfersRetryFailed
			}
			clickPaintedHit(t, driver, retry)
			waitSFTP(t, state, session, func(view *sftpView) bool { return state.transferConflictView() == view })
			if c.failed != 0 || c.retryCount != 0 || c.pending != 1 || attempts.Load() != 2 {
				t.Fatalf("conflict: failed=%d retryable=%d pending=%d attempts=%d", c.failed, c.retryCount, c.pending, attempts.Load())
			}
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			want, opens, pending, completed := "guide\n", int32(2), 1, 0
			if tc.replace {
				clickPaintedHit(t, driver, hitTransferConflictReplace)
				waitSFTP(t, state, session, func(*sftpView) bool { return c.completed == 1 })
				want, opens, pending, completed = "second\n", 3, 0, 1
			} else {
				clickPaintedHit(t, driver, hitTransferConflictCancel)
			}
			if state.transferConflictView() != nil || len(c.entries) != 1 || c.entries[0].id != entry.id ||
				c.failed != 0 || c.pending != pending || c.completed != completed || attempts.Load() != opens {
				t.Fatalf("after decision: entries=%d failed=%d pending=%d completed=%d attempts=%d", len(c.entries), c.failed, c.pending, c.completed, attempts.Load())
			}
			dest.mu.Lock()
			got := string(dest.files[dir+"/docs/guide.md"])
			dest.mu.Unlock()
			if got != want {
				t.Fatalf("destination contains %q, want %q", got, want)
			}
		})
	}
}
