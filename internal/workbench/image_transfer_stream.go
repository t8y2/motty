package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"motty/internal/sshconn"
)

// errImageTransferStalled reports that no bytes reached the target for the
// stall window while the transfer was still expected to be running.
var errImageTransferStalled = errors.New("workbench: image transfer stalled")

// imageStreamConnection is the part of a connection a streamed image transfer
// needs: a command whose stdout is handed to a writer and whose stdin is read
// from a reader, with stderr captured separately and an exit status preserved.
// Both real SSH connections and test doubles implement it.
type imageStreamConnection interface {
	PipeCommandResult(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error)
}

type imageStreamOptions struct {
	// stall cancels the transfer when no bytes reach the target for this long.
	// Zero disables the watchdog.
	stall time.Duration
	// onProgress receives the cumulative bytes the target has read. It is
	// called from the stream's copy goroutine and must be concurrency-safe.
	onProgress func(delivered int64)
}

// imageTransferSideError is one end of the pipeline failing: a transport error,
// a non-zero exit status, or both. The side names which command produced it so
// the dialog can say whether the save or the load failed.
type imageTransferSideError struct {
	side     string
	exitCode int
	stderr   string
	err      error
}

func (e *imageTransferSideError) Error() string {
	if e.stderr != "" {
		return e.stderr
	}
	if e.err != nil {
		return e.err.Error()
	}
	if e.exitCode != 0 {
		return fmt.Sprintf("%s exited with status %d", e.side, e.exitCode)
	}
	return e.side + " failed"
}

func (e *imageTransferSideError) Unwrap() error { return e.err }

// streamImage pipes the source command's stdout into the target command's
// stdin. The two commands are treated as one unit: when either end fails the
// other is canceled and the pipe is closed with an error so neither end is
// left blocked on a half-finished archive. Success requires both commands to
// exit with status zero and the source's stdout to finish before the target's
// stdin is closed cleanly.
func streamImage(ctx context.Context, source imageStreamConnection, saveCommand string, target imageStreamConnection, loadCommand string, opts imageStreamOptions) (int64, error) {
	parent := ctx
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	pr, pw := io.Pipe()
	var delivered atomic.Int64
	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())

	var rootMu sync.Mutex
	var rootErr error
	setRoot := func(err error) {
		if err == nil {
			return
		}
		rootMu.Lock()
		if rootErr == nil {
			rootErr = err
		}
		rootMu.Unlock()
	}
	root := func() error {
		rootMu.Lock()
		defer rootMu.Unlock()
		return rootErr
	}

	stopped := make(chan struct{})
	// Canceling the operation (user cancel, watchdog, or the other side's
	// failure) must unblock both ends: closing the pipe reader makes the
	// target stop reading, and closing the writer makes the source stop
	// writing, so neither copy goroutine can sit on a full pipe forever.
	go func() {
		select {
		case <-ctx.Done():
			_ = pr.CloseWithError(ctx.Err())
			_ = pw.CloseWithError(ctx.Err())
		case <-stopped:
		}
	}()
	if opts.stall > 0 {
		go func() {
			interval := opts.stall / 4
			if interval < 100*time.Millisecond {
				interval = 100 * time.Millisecond
			}
			ticker := time.NewTicker(interval) //appaudit:allow stall watchdog for one running transfer stream, stopped when the stream ends
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-stopped:
					return
				case <-ticker.C:
					if time.Since(time.Unix(0, lastActivity.Load())) >= opts.stall {
						setRoot(errImageTransferStalled)
						cancel()
						return
					}
				}
			}
		}()
	}

	type outcome struct {
		res sshconn.ExecResult
		err error
	}
	sourceDone := make(chan outcome, 1)
	targetDone := make(chan outcome, 1)

	go func() {
		res, err := source.PipeCommandResult(ctx, saveCommand, nil, pw)
		sourceDone <- outcome{res: res, err: err}
		if err != nil || res.ExitCode != 0 {
			failure := imageCommandFailure("source", res, err)
			setRoot(failure)
			_ = pw.CloseWithError(failure)
			cancel()
			return
		}
		_ = pw.Close()
	}()

	counting := &imageCountingReader{reader: pr, delivered: &delivered, lastActivity: &lastActivity, onProgress: opts.onProgress}
	go func() {
		res, err := target.PipeCommandResult(ctx, loadCommand, counting, io.Discard)
		targetDone <- outcome{res: res, err: err}
		if err != nil || res.ExitCode != 0 {
			failure := imageCommandFailure("target", res, err)
			setRoot(failure)
			_ = pr.CloseWithError(failure)
			_ = pw.CloseWithError(failure)
			cancel()
			return
		}
		_ = pr.Close()
	}()

	sourceOutcome := <-sourceDone
	targetOutcome := <-targetDone
	close(stopped)

	// A canceled caller always sees cancellation: closing the pipes to unblock
	// the two copy goroutines makes those ends report a closed pipe, which is
	// the consequence of the cancel, not a failure to show the user.
	if err := parent.Err(); err != nil {
		return delivered.Load(), err
	}
	if failure := root(); failure != nil {
		return delivered.Load(), failure
	}
	if sourceOutcome.err != nil {
		return delivered.Load(), imageCommandFailure("source", sourceOutcome.res, sourceOutcome.err)
	}
	if targetOutcome.err != nil {
		return delivered.Load(), imageCommandFailure("target", targetOutcome.res, targetOutcome.err)
	}
	if sourceOutcome.res.ExitCode != 0 {
		return delivered.Load(), imageCommandFailure("source", sourceOutcome.res, nil)
	}
	if targetOutcome.res.ExitCode != 0 {
		return delivered.Load(), imageCommandFailure("target", targetOutcome.res, nil)
	}
	return delivered.Load(), nil
}

func imageCommandFailure(side string, res sshconn.ExecResult, err error) error {
	// A canceled command reports its cancellation through the context; let the
	// caller see a clean canceled error rather than a side failure built from a
	// context error that another end caused.
	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && res.ExitCode == 0 && strings.TrimSpace(string(res.Stderr)) == "" {
		return err
	}
	stderr := strings.TrimSpace(string(res.Stderr))
	if line, _, found := strings.Cut(stderr, "\n"); found && line != "" {
		stderr = line
	}
	return &imageTransferSideError{side: side, exitCode: res.ExitCode, stderr: stderr, err: err}
}

type imageCountingReader struct {
	reader       io.Reader
	delivered    *atomic.Int64
	lastActivity *atomic.Int64
	onProgress   func(int64)
}

func (r *imageCountingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		total := r.delivered.Add(int64(n))
		r.lastActivity.Store(time.Now().UnixNano())
		if r.onProgress != nil {
			r.onProgress(total)
		}
	}
	return n, err
}
