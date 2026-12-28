package sftpclient

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const chunk = 32 * 1024

// gateRemote serves files whose reads each wait for a token from the test, so a
// test decides exactly when bytes move.
type gateRemote struct {
	gates  map[string]chan struct{}
	chunks int
	closed chan struct{}
	once   sync.Once
	// reads counts the reads that began, so a test can wait for a transfer to be
	// blocked in one.
	reads atomic.Int32
}

func newGateRemote(chunks int, names ...string) *gateRemote {
	remote := &gateRemote{gates: map[string]chan struct{}{}, chunks: chunks, closed: make(chan struct{})}
	for _, name := range names {
		remote.gates[name] = make(chan struct{}, 64)
	}
	return remote
}

func (remote *gateRemote) release(name string, tokens int) {
	for range tokens {
		remote.gates[name] <- struct{}{}
	}
}

type gateFile struct {
	remote *gateRemote
	name   string
	sent   int
}

func (file *gateFile) Read(destination []byte) (int, error) {
	if file.sent >= file.remote.chunks {
		return 0, io.EOF
	}
	file.remote.reads.Add(1)
	select {
	case <-file.remote.gates[file.name]:
	case <-file.remote.closed:
		return 0, os.ErrClosed
	}
	file.sent++
	count := min(chunk, len(destination))
	for index := range count {
		destination[index] = 'x'
	}
	return count, nil
}
func (file *gateFile) Write([]byte) (int, error) { return 0, os.ErrPermission }
func (file *gateFile) Seek(offset int64, whence int) (int64, error) {
	if whence == io.SeekStart {
		file.sent = int(offset / chunk)
		return offset, nil
	}
	return int64(file.sent * chunk), nil
}
func (file *gateFile) Close() error         { return nil }
func (file *gateFile) Sync() error          { return nil }
func (file *gateFile) Truncate(int64) error { return nil }
func (file *gateFile) Stat() (os.FileInfo, error) {
	return fakeInfo{name: file.name, size: int64(file.remote.chunks * chunk), mode: 0o600}, nil
}
func (remote *gateRemote) Getwd() (string, error)                { return "/", nil }
func (remote *gateRemote) ReadDir(string) ([]os.FileInfo, error) { return nil, nil }
func (remote *gateRemote) Open(name string) (io.ReadCloser, error) {
	return &gateFile{remote: remote, name: filepath.Base(name)}, nil
}
func (remote *gateRemote) Close() error {
	remote.once.Do(func() { close(remote.closed) })
	return nil
}
func (remote *gateRemote) Lstat(name string) (os.FileInfo, error) {
	return fakeInfo{name: filepath.Base(name), size: int64(remote.chunks * chunk), mode: 0o600}, nil
}
func (remote *gateRemote) OpenTransferFile(name string, _ int) (TransferFile, error) {
	return &gateFile{remote: remote, name: filepath.Base(name)}, nil
}
func (remote *gateRemote) Mkdir(string) error               { return nil }
func (remote *gateRemote) Rename(string, string) error      { return nil }
func (remote *gateRemote) PosixRename(string, string) error { return nil }
func (remote *gateRemote) Remove(string) error              { return nil }
func (remote *gateRemote) Chmod(string, os.FileMode) error  { return nil }

func snapshotOf(worker *Worker, id uint64) TransferSnapshot {
	for _, snapshot := range worker.Transfers(nil) {
		if snapshot.ID == id {
			return snapshot
		}
	}
	return TransferSnapshot{}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestTransfersRunInParallelUpToTheLimit(t *testing.T) {
	remote := newGateRemote(2, "a", "b", "c")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	worker.SetParallel(2)
	dir := t.TempDir()
	var ids []uint64
	for _, name := range []string{"a", "b", "c"} {
		id, queued := worker.QueueDownload("/"+name, filepath.Join(dir, name), false, ExistingReplace)
		if !queued {
			t.Fatal("not queued")
		}
		ids = append(ids, id)
	}
	waitFor(t, "two running", func() bool {
		return snapshotOf(worker, ids[0]).State == TransferRunning && snapshotOf(worker, ids[1]).State == TransferRunning
	})
	if state := snapshotOf(worker, ids[2]).State; state != TransferQueued {
		t.Fatalf("the third transfer is %d, want queued", state)
	}
	// Finishing one lets the third start.
	remote.release("a", 2)
	waitFor(t, "the third to start", func() bool { return snapshotOf(worker, ids[2]).State == TransferRunning })
	remote.release("b", 2)
	remote.release("c", 2)
	for range 3 {
		if result := waitResult(t, worker); result.Err != nil {
			t.Fatalf("result %+v", result)
		}
	}
}

func TestAPausedTransferHoldsItsPlaceAndGoesOnWhereItStopped(t *testing.T) {
	remote := newGateRemote(4, "a")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	target := filepath.Join(t.TempDir(), "a")
	id, _ := worker.QueueDownload("/a", target, false, ExistingReplace)
	remote.release("a", 1)
	waitFor(t, "the first chunk", func() bool { return snapshotOf(worker, id).BytesDone == chunk })

	if !worker.Pause(id) || worker.Pause(id) {
		t.Fatal("pausing once must work and pausing twice must not")
	}
	remote.release("a", 3) // the read in progress ends; nothing after it may move
	waitFor(t, "the transfer to hold", func() bool { return snapshotOf(worker, id).BytesDone == 2*chunk })
	time.Sleep(30 * time.Millisecond)
	if snapshot := snapshotOf(worker, id); snapshot.State != TransferPaused || snapshot.BytesDone != 2*chunk || snapshot.BytesPerSecond != 0 {
		t.Fatalf("paused snapshot = %+v", snapshot)
	}
	if !worker.Resume(id) || worker.Resume(id) {
		t.Fatal("resuming once must work and resuming twice must not")
	}
	result := waitResult(t, worker)
	if result.Err != nil || result.Bytes != 4*chunk {
		t.Fatalf("result = %+v", result)
	}
	if info, err := os.Stat(target); err != nil || info.Size() != 4*chunk {
		t.Fatalf("file = %v, %v", info, err)
	}
}

func TestAQueuedTransferThatIsPausedDoesNotStartUntilResumed(t *testing.T) {
	remote := newGateRemote(1, "a", "b")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	worker.SetParallel(1)
	dir := t.TempDir()
	first, _ := worker.QueueDownload("/a", filepath.Join(dir, "a"), false, ExistingReplace)
	second, _ := worker.QueueDownload("/b", filepath.Join(dir, "b"), false, ExistingReplace)
	waitFor(t, "the first to run", func() bool { return snapshotOf(worker, first).State == TransferRunning })
	if !worker.Pause(second) {
		t.Fatal("a queued transfer could not be paused")
	}
	remote.release("a", 1)
	waitResult(t, worker)
	time.Sleep(30 * time.Millisecond)
	if state := snapshotOf(worker, second).State; state != TransferPaused {
		t.Fatalf("the paused transfer is %d", state)
	}
	worker.Resume(second)
	remote.release("b", 1)
	if result := waitResult(t, worker); result.Err != nil || result.TransferID != second {
		t.Fatalf("result = %+v", result)
	}
}

func TestCancellingOneTransferLeavesTheOthersRunning(t *testing.T) {
	remote := newGateRemote(2, "a", "b")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	dir := t.TempDir()
	a, _ := worker.QueueDownload("/a", filepath.Join(dir, "a"), false, ExistingReplace)
	b, _ := worker.QueueDownload("/b", filepath.Join(dir, "b"), false, ExistingReplace)
	waitFor(t, "both running", func() bool {
		return snapshotOf(worker, a).State == TransferRunning && snapshotOf(worker, b).State == TransferRunning
	})
	remote.release("a", 1)
	waitFor(t, "a to move", func() bool { return snapshotOf(worker, a).BytesDone == chunk })
	worker.CancelTransfer(a)
	remote.release("a", 1) // lets its blocked read return, where it sees the cancel
	if result := waitResult(t, worker); result.TransferID != a || !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("the cancelled transfer's result = %+v", result)
	}
	select {
	case <-remote.closed:
		t.Fatal("cancelling one transfer closed the subsystem the other uses")
	default:
	}
	remote.release("b", 2)
	if result := waitResult(t, worker); result.TransferID != b || result.Err != nil {
		t.Fatalf("the other transfer's result = %+v", result)
	}
}

func TestTheSpeedIsMeasuredOverAWindowAndSmoothed(t *testing.T) {
	remote := newGateRemote(4, "a")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	var offset atomic.Int64
	start := time.Unix(1_700_000_000, 0)
	worker.clock = func() time.Time { return start.Add(time.Duration(offset.Load())) }
	id, _ := worker.QueueDownload("/a", filepath.Join(t.TempDir(), "a"), false, ExistingReplace)
	waitFor(t, "the first read", func() bool { return remote.reads.Load() >= 1 })

	offset.Store(int64(time.Second)) // one chunk in one second
	remote.release("a", 1)
	waitFor(t, "the first measure", func() bool { return snapshotOf(worker, id).BytesPerSecond == chunk })

	offset.Store(int64(3 * time.Second)) // the next chunk took two seconds: 16 KiB/s
	remote.release("a", 1)
	waitFor(t, "the second measure", func() bool { return snapshotOf(worker, id).BytesDone == 2*chunk })
	// 0.6*32768 + 0.4*16384
	full := float64(chunk)
	want := int64(0.6*full + 0.4*full/2)
	if got := snapshotOf(worker, id).BytesPerSecond; got != want {
		t.Fatalf("speed = %d, want %d", got, want)
	}
	remote.release("a", 2)
	waitResult(t, worker)
	if got := snapshotOf(worker, id).BytesPerSecond; got != 0 {
		t.Fatalf("a finished transfer still has a speed of %d", got)
	}
}

func TestCanceledQueuedTaskCanRetryOrBeForgottenImmediately(t *testing.T) {
	remote := newGateRemote(1, "a", "b")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer func() { worker.Close(); <-worker.Done() }()
	worker.SetParallel(1)
	active, _ := worker.QueueDownload("/a", filepath.Join(t.TempDir(), "a"), false, ExistingFail)
	queued, _ := worker.QueueDownload("/b", filepath.Join(t.TempDir(), "b"), false, ExistingFail)
	if snapshotOf(worker, queued).State != TransferQueued {
		t.Fatal("second task did not queue")
	}
	if !worker.CancelTransfer(queued) || !snapshotOf(worker, queued).Retryable {
		t.Fatal("queued cancellation was not settled")
	}
	if !worker.Retry(queued, ExistingFail) {
		t.Fatal("queued canceled task could not retry")
	}
	if !worker.CancelTransfer(queued) || !worker.ForgetTransfer(queued) {
		t.Fatal("queued canceled task could not be removed")
	}
	if snapshotOf(worker, active).State != TransferRunning {
		t.Fatal("canceling queued work affected the active task")
	}
}

func TestRetryEntersTheTailOfTheQueue(t *testing.T) {
	remote := newGateRemote(1, "retry", "running", "waiting")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer func() { worker.Close(); <-worker.Done() }()
	worker.SetParallel(1)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "retry"), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	queue := func(name string) uint64 {
		t.Helper()
		id, ok := worker.QueueDownload("/"+name, filepath.Join(dir, name), false, ExistingFail)
		if !ok {
			t.Fatalf("%s did not queue", name)
		}
		return id
	}
	retry := queue("retry")
	if result := waitResult(t, worker); result.TransferID != retry || !errors.Is(result.Err, ErrDestinationExists) {
		t.Fatalf("first attempt: %+v", result)
	}
	running, waiting := queue("running"), queue("waiting")
	if !worker.Retry(retry, ExistingReplace) {
		t.Fatal("retry was rejected")
	}
	if again, ahead := snapshotOf(worker, retry), snapshotOf(worker, waiting); again.State != TransferQueued || ahead.State != TransferQueued || again.QueueOrder <= ahead.QueueOrder {
		t.Fatalf("retry did not queue behind waiting: retry=%+v waiting=%+v", again, ahead)
	}
	remote.release("running", 1)
	if result := waitResult(t, worker); result.TransferID != running || result.Err != nil {
		t.Fatalf("running: %+v", result)
	}
	waitFor(t, "older waiting job to run before the retry", func() bool {
		return snapshotOf(worker, waiting).State == TransferRunning
	})
	if snapshotOf(worker, retry).State != TransferQueued {
		t.Fatal("retry got the slot before the older waiting job")
	}
	remote.release("waiting", 1)
	remote.release("retry", 1)
	for _, id := range []uint64{waiting, retry} {
		if result := waitResult(t, worker); result.TransferID != id || result.Err != nil {
			t.Fatalf("job %d result: %+v", id, result)
		}
	}
}

func TestACancelIsNotForgottenUntilItsCopySettles(t *testing.T) {
	remote := newGateRemote(1, "a", "b")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer func() { worker.Close(); <-worker.Done() }()
	dir := t.TempDir()
	first, _ := worker.QueueDownload("/a", filepath.Join(dir, "a"), false, ExistingFail)
	worker.QueueDownload("/b", filepath.Join(dir, "b"), false, ExistingFail)
	for index := 2; index < 2*maxQueuedRequests; index++ {
		if _, ok := worker.QueueDownload("/a", filepath.Join(dir, fmt.Sprint(index)), false, ExistingFail); !ok {
			t.Fatal("a download was rejected")
		}
	}
	waitFor(t, "both copies blocked in reads", func() bool { return remote.reads.Load() >= 2 })
	worker.CancelTransfer(first)
	if _, ok := worker.QueueDownload("/a", filepath.Join(dir, "extra"), false, ExistingFail); !ok {
		t.Fatal("a download queued during a cancellation was rejected")
	}
	if worker.ForgetTransfer(first) {
		t.Fatal("forgot a cancellation whose copy is still active")
	}
	if !worker.stopped(worker.snapshot(), first) {
		t.Fatal("the cancellation signal was lost")
	}
	remote.release("a", 1)
	if result := waitResult(t, worker); result.TransferID != first || !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("result=%+v", result)
	}
	waitFor(t, "the canceled copy settles", func() bool { return worker.ForgetTransfer(first) })
}

// Transfers that start together wait for one subsystem, and a listing asks for its
// own. The first to arrive serves them all and the spare one is closed, but not
// when the opener holds one remote and hands out the same one every time.
func TestTransfersStartingTogetherUseOneSubsystem(t *testing.T) {
	for name, opens := range map[string]int{"opened": 2, "held": 1} {
		t.Run(name, func(t *testing.T) {
			remotes := []*gateRemote{newGateRemote(1, "a", "b"), newGateRemote(1, "a", "b")}[:opens]
			closed := func() (count int) {
				for _, remote := range remotes {
					select {
					case <-remote.closed:
						count++
					default:
					}
				}
				return count
			}
			var asked atomic.Int32
			together := make(chan struct{})
			worker := NewWorker(func() (Remote, error) {
				index := int(asked.Add(1)) - 1
				<-together
				return remotes[index%opens], nil
			}, nil)
			defer func() {
				worker.Close()
				for _, remote := range remotes {
					remote.Close()
				}
				<-worker.Done()
			}()
			dir := t.TempDir()
			worker.QueueDownload("/a", filepath.Join(dir, "a"), false, ExistingFail)
			worker.QueueDownload("/b", filepath.Join(dir, "b"), false, ExistingFail)
			waitFor(t, "the transfers to ask for a subsystem", func() bool { return asked.Load() == 1 })
			worker.ListNames("/")
			waitFor(t, "the listing to ask for its own", func() bool { return asked.Load() == 2 })
			close(together)
			waitFor(t, "the spare subsystem to be closed", func() bool { return closed() == opens-1 })
			for _, remote := range remotes {
				remote.release("a", 1)
				remote.release("b", 1)
			}
			for range 3 {
				if result := resultWithin(t, worker, 10*time.Second); result.Err != nil {
					t.Fatalf("result = %+v", result)
				}
			}
			if got := asked.Load(); got != 2 {
				t.Fatalf("%d subsystems asked for, want one for both transfers and one for the listing", got)
			}
			if got := closed(); got != opens-1 {
				t.Fatalf("%d of %d subsystems closed after both transfers", got, opens)
			}
		})
	}
}
