package sftpclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/sftp"
)

const sharedBlock = 32 << 10

var errUnanswered = errors.New("the server never answers this read")

// sharedSubsystem is the client's end of one SFTP subsystem. It follows the
// reads of each handle, to tell a pipelined download from a sequential one.
type sharedSubsystem struct {
	net.Conn
	number int
	bench  *subsystemBench
	reads  atomic.Int32
	closed atomic.Bool

	mu        sync.Mutex
	replies   []byte
	waiting   map[uint32]string // the handle of each unanswered read
	pipelined bool
}

func (s *sharedSubsystem) Write(p []byte) (int, error) {
	if len(p) > 21 && p[4] == 5 { // SSH_FXP_READ: id, handle, offset, length
		offset := binary.BigEndian.Uint64(p[len(p)-12:])
		s.reads.Add(1)
		s.mu.Lock()
		handle := string(p[13 : len(p)-12])
		for _, other := range s.waiting {
			s.pipelined = s.pipelined || other == handle
		}
		s.waiting[binary.BigEndian.Uint32(p[5:])] = handle
		s.mu.Unlock()
		if err := s.bench.read(s.number, p, offset); err == errUnanswered {
			return len(p), nil
		} else if err != nil {
			return 0, err
		}
	}
	return s.Conn.Write(p)
}

func (s *sharedSubsystem) Read(p []byte) (int, error) {
	n, err := s.Conn.Read(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies = append(s.replies, p[:n]...)
	for len(s.replies) >= 9 {
		size := 4 + int(binary.BigEndian.Uint32(s.replies))
		if len(s.replies) < size {
			break
		}
		delete(s.waiting, binary.BigEndian.Uint32(s.replies[5:]))
		s.replies = s.replies[size:]
	}
	return n, err
}

func (s *sharedSubsystem) Close() error {
	s.closed.Store(true)
	return s.Conn.Close()
}

// subsystemBench is a worker with every subsystem it opened in view. Closing it,
// as the end of the test does, must leave none of them open.
type subsystemBench struct {
	*Worker
	dir     string
	data    []byte            // what dir/file holds
	targets map[uint64]string // where each download saves it
	gate    chan error        // when set, every open waits here for its outcome
	admit   func()            // lets the opens waiting at the gate, and later ones, succeed
	dead    atomic.Bool       // the SSH connection under the subsystems is gone

	unwatched bool // no subsystem learns by itself that it has ended

	// read sees each read of a file before it is sent. It may spoil the packet,
	// leave the read without an answer, or fail to send it.
	read func(subsystem int, packet []byte, offset uint64) error

	mu   sync.Mutex
	subs []*sharedSubsystem
}

func newSubsystemBench(t *testing.T) *subsystemBench {
	_, data := randomFile(t, 12*sharedBlock+17)
	b := &subsystemBench{
		dir: t.TempDir(), data: data, targets: map[uint64]string{},
		read: func(int, []byte, uint64) error { return nil },
	}
	if err := os.WriteFile(filepath.Join(b.dir, "file"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	b.admit = sync.OnceFunc(func() { close(b.gate) })
	b.Worker = NewWorker(b.openSubsystem, nil)
	t.Cleanup(func() {
		if b.gate != nil {
			b.admit()
		}
		b.Close()
		<-b.Done()
		b.requireLive(t)
		for _, sub := range b.subs {
			sub.Close()
		}
	})
	return b
}

func (b *subsystemBench) openSubsystem() (Remote, error) {
	near, far := net.Pipe()
	b.mu.Lock()
	sub := &sharedSubsystem{Conn: near, number: len(b.subs), bench: b, waiting: map[uint32]string{}}
	b.subs = append(b.subs, sub)
	b.mu.Unlock()
	if b.gate != nil {
		if err := <-b.gate; err != nil {
			sub.Close()
			return nil, err
		}
	}
	server, err := sftp.NewServer(far, sftp.WithServerWorkingDirectory(b.dir), sftp.ReadOnly())
	if err != nil {
		return nil, err
	}
	go func() { defer server.Close(); _ = server.Serve() }()
	client, err := sftp.NewClientPipe(sub, sub)
	if err != nil {
		return nil, err
	}
	opened, err := openedRemote(context.Background(), client, nil, nil)
	if b.unwatched {
		opened = remote{Client: client, liveness: &remoteLiveness{}}
	}
	return WithLiveness(opened, func() bool { return !b.dead.Load() }), err
}

func (b *subsystemBench) queue(t *testing.T, remote string, policy ExistingPolicy) uint64 {
	t.Helper()
	target := filepath.Join(t.TempDir(), "saved")
	id, ok := b.QueueDownload(remote, target, false, policy)
	if !ok {
		t.Fatal("download not queued")
	}
	b.targets[id] = target
	return id
}

// hold opens the worker's first subsystem, on which no read from offset on is
// answered, and queues downloads until they all wait there. The opens after it
// wait for the gate.
func (b *subsystemBench) hold(t *testing.T, offset uint64, policy ExistingPolicy, remotes ...string) (ids []uint64) {
	t.Helper()
	b.read = func(subsystem int, _ []byte, at uint64) error {
		if subsystem == 0 && at >= offset {
			return errUnanswered
		}
		return nil
	}
	// Names only: a full listing reads the server's account files as well, and
	// sends a second result once it has resolved the links.
	if !b.ListNames(".") {
		t.Fatal("listing not queued")
	}
	if result := b.result(t); result.Err != nil {
		t.Fatal(result.Err)
	}
	b.gate = make(chan error)
	for _, remote := range remotes {
		ids = append(ids, b.queue(t, remote, policy))
	}
	synctest.Wait()
	return ids
}

// lose ends the first subsystem from the server's side and waits until every
// download it held is opening another, waiting for one, or over.
func (b *subsystemBench) lose() {
	b.subs[0].Conn.Close()
	synctest.Wait()
}

// settle gives the open waiting at the gate its outcome.
func (b *subsystemBench) settle(t *testing.T, err error) {
	t.Helper()
	select {
	case b.gate <- err:
	case <-time.After(5 * time.Second):
		t.Fatal("no subsystem is being opened")
	}
}

// result is the next one to arrive without anything else happening first.
func (b *subsystemBench) result(t *testing.T) Result {
	t.Helper()
	return resultWithin(t, b.Worker, 5*time.Second)
}

func (b *subsystemBench) opened() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

func (b *subsystemBench) requireLive(t *testing.T, want ...int) {
	t.Helper()
	synctest.Wait()
	var live []int
	for _, sub := range b.subs {
		if !sub.closed.Load() {
			live = append(live, sub.number)
		}
	}
	if !slices.Equal(live, want) {
		t.Errorf("subsystems %v are open, want %v", live, want)
	}
}

func (b *subsystemBench) requireSaved(t *testing.T, result Result) {
	t.Helper()
	size := int64(len(b.data))
	if result.Err != nil || result.Files != 1 || result.Bytes != size {
		t.Errorf("download %d: files=%d bytes=%d err=%v", result.TransferID, result.Files, result.Bytes, result.Err)
		return
	}
	if got, err := os.ReadFile(b.targets[result.TransferID]); err != nil || !bytes.Equal(got, b.data) {
		t.Errorf("download %d saved %d bytes, err %v", result.TransferID, len(got), err)
	}
	if s := snapshotOf(b.Worker, result.TransferID); s.State != TransferCompleted || s.FilesDone != 1 || s.BytesDone != size || s.Resumed != result.Resumed {
		t.Errorf("download %d ended as %+v", result.TransferID, s)
	}
}

// requireKept checks that a failed download left all it had, and no more.
func (b *subsystemBench) requireKept(t *testing.T, result Result, size int, want ...error) {
	t.Helper()
	for _, err := range want {
		if !errors.Is(result.Err, err) {
			t.Errorf("download %d: got %v, want %v", result.TransferID, result.Err, err)
		}
	}
	target := b.targets[result.TransferID]
	requireExists(t, target, false)
	if got, err := os.ReadFile(localPartialPath(target)); err != nil || !bytes.Equal(got, b.data[:size]) {
		t.Errorf("download %d kept %d bytes, err %v, want %d", result.TransferID, len(got), err, size)
	}
}

func TestConcurrentRecoveriesShareOneSubsystem(t *testing.T) {
	for name, received := range map[string]int{"part of each file": 4 * sharedBlock, "nothing yet": 0} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newSubsystemBench(t)
				b.hold(t, uint64(received), ExistingReplace, "file", "file")
				b.lose()
				if got := b.opened() - 1; got != 1 {
					t.Errorf("two recoveries opened %d replacements, want 1", got)
				}
				b.requireLive(t, 1) // the lost one is closed first: the server may allow only one
				b.admit()
				for range 2 {
					result := b.result(t)
					b.requireSaved(t, result)
					if result.Resumed != int64(received) {
						t.Errorf("download %d resumed %d bytes, want %d", result.TransferID, result.Resumed, received)
					}
				}
				b.requireLive(t, 1)
			})
		})
	}
}

// The replacement may be the download's own, or one it finds when its turn to
// retry comes.
func TestRetryUsesCurrentSubsystem(t *testing.T) {
	for _, tc := range []struct {
		name      string
		policy    ExistingPolicy
		subsystem int    // where the server refuses one read ...
		offset    uint64 // ... at this offset
		resumed   int64  // by both downloads
		unwatched bool
	}{
		{"refused after recovering", ExistingReplace, 1, 5 * sharedBlock, 4 * sharedBlock, false},
		{"refused after recovering, resumed", ExistingResume, 1, 5 * sharedBlock, (4 + 5) * sharedBlock, false},
		{"refused before the loss", ExistingReplace, 0, 2 * sharedBlock, 4 * sharedBlock, false},
		{"refused before the loss, resumed", ExistingResume, 0, 2 * sharedBlock, (4 + 2) * sharedBlock, false},
		{"refused before the loss, unwatched", ExistingReplace, 0, 2 * sharedBlock, 4 * sharedBlock, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newSubsystemBench(t)
				b.unwatched = tc.unwatched
				b.hold(t, 4*sharedBlock, tc.policy, "file")
				var refused atomic.Bool
				held := b.read
				b.read = func(subsystem int, packet []byte, offset uint64) error {
					// The server answers an unknown handle with a bare
					// SSH_FX_FAILURE, as a gateway does to a second file.
					if subsystem == tc.subsystem && offset == tc.offset && refused.CompareAndSwap(false, true) {
						packet[13] = 'x'
					}
					return held(subsystem, packet, offset)
				}
				b.queue(t, "file", tc.policy)
				synctest.Wait()
				b.lose()
				b.admit()
				var resumed int64
				for range 2 {
					result := b.result(t)
					b.requireSaved(t, result)
					resumed += result.Resumed
				}
				if !refused.Load() || resumed != tc.resumed {
					t.Errorf("refused=%v, resumed %d bytes in total, want %d", refused.Load(), resumed, tc.resumed)
				}
				if b.opened() != 2 {
					t.Fatalf("opened %d subsystems, want the retry to use the current one", b.opened())
				}
				// 14 reads take a file from its start to its end. The refused
				// attempt got through its prefix and one block more.
				if sub := b.subs[1]; tc.subsystem == 1 && (sub.pipelined || sub.reads.Load() != 14+6+14) {
					t.Errorf("pipelined=%v, %d reads after the loss, want 34, one at a time", sub.pipelined, sub.reads.Load())
				}
				b.requireLive(t, 1)
			})
		})
	}
}

// A write on an ended SSH channel fails with io.EOF, and pkg/sftp wraps that in
// the error of the read it was sending.
func TestUnsentReadIsNotTheEndOfTheFile(t *testing.T) {
	for _, tc := range []struct {
		name     string
		received int
		err      error
		dead     bool
	}{
		{"nothing yet", 0, io.EOF, false},
		{"part of the file", 4 * sharedBlock, io.EOF, false},
		{"stream closed", 4 * sharedBlock, io.ErrClosedPipe, false},
		{"nothing yet, lost transport", 0, io.EOF, true},
		{"part of the file, lost transport", 4 * sharedBlock, io.EOF, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newSubsystemBench(t)
				b.read = func(subsystem int, _ []byte, offset uint64) error {
					if subsystem == 0 && offset >= uint64(tc.received) {
						b.dead.Store(tc.dead)
						return tc.err
					}
					return nil
				}
				b.queue(t, "file", ExistingReplace)
				if result := b.result(t); tc.dead {
					b.requireKept(t, result, tc.received, tc.err)
				} else {
					b.requireSaved(t, result)
				}
			})
		})
	}
}

func TestFailedReopenEndsEveryRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newSubsystemBench(t)
		b.hold(t, 4*sharedBlock, ExistingReplace, "file", "file")
		b.lose()
		refused := errors.New("no more sessions")
		b.settle(t, refused)
		for range 2 {
			b.requireKept(t, b.result(t), 4*sharedBlock, sftp.ErrSSHFxConnectionLost, refused)
		}
		// The failure is not kept: the next download opens its own.
		b.queue(t, "file", ExistingReplace)
		b.settle(t, nil)
		b.requireSaved(t, b.result(t))
		b.requireLive(t, 2)
	})
}

func TestCancelWhileReopening(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel func(b *subsystemBench, opener, waiter uint64)
		ended  int // downloads that end before the open does
		saved  int
		opens  int // replacements, with one more download asked for meanwhile
	}{
		{"the one waiting", func(b *subsystemBench, _, waiter uint64) { b.CancelTransfer(waiter) }, 1, 2, 1},
		{"the one opening", func(b *subsystemBench, opener, _ uint64) { b.CancelTransfer(opener) }, 1, 2, 1},
		{"both", func(b *subsystemBench, opener, waiter uint64) {
			b.CancelTransfer(waiter)
			synctest.Wait()
			b.CancelTransfer(opener) // the only one left, so the subsystem goes too
		}, 2, 1, 2},
		{"the worker", func(b *subsystemBench, _, _ uint64) { b.Cancel() }, 2, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newSubsystemBench(t)
				ids := b.hold(t, 4*sharedBlock, ExistingReplace, "file", "file")
				b.Pause(ids[1]) // so that ids[0] is the one to open
				b.lose()
				b.Resume(ids[1])
				synctest.Wait()

				tc.cancel(b, ids[0], ids[1])
				for range tc.ended {
					b.requireKept(t, b.result(t), 4*sharedBlock, ErrCanceled)
				}
				b.queue(t, "file", ExistingReplace)
				synctest.Wait()
				if got := b.opened() - 1; got != tc.opens {
					t.Errorf("opened %d replacements, want %d", got, tc.opens)
				}
				b.admit()
				saved := 0
				for range 3 - tc.ended {
					if result := b.result(t); errors.Is(result.Err, ErrCanceled) {
						b.requireKept(t, result, 4*sharedBlock)
					} else {
						b.requireSaved(t, result)
						saved++
					}
				}
				if saved != tc.saved {
					t.Errorf("%d downloads were saved, want %d", saved, tc.saved)
				}
				b.requireLive(t, tc.opens)
			})
		})
	}
}

// Everything arrived but the reply that says so.
func TestDownloadLostEndOfFile(t *testing.T) {
	for _, tc := range []struct {
		name                string
		dead, change, pause bool
		wantErr             error
	}{
		{name: "live transport"},
		{name: "paused meanwhile", pause: true},
		{name: "lost transport", dead: true, wantErr: sftp.ErrSSHFxConnectionLost},
		{name: "changed file", change: true, wantErr: ErrResumeMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newSubsystemBench(t)
				id := b.hold(t, 12*sharedBlock+1, ExistingReplace, "file")[0]
				b.dead.Store(tc.dead)
				if tc.change {
					if err := os.WriteFile(filepath.Join(b.dir, "file"), append(bytes.Clone(b.data), '.'), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				b.lose()
				if tc.pause {
					b.Pause(id)
				}
				b.admit()
				if tc.pause {
					synctest.Wait()
					requireExists(t, b.targets[id], false)
					b.Resume(id)
				}
				result := b.result(t)
				if tc.wantErr != nil {
					b.requireKept(t, result, len(b.data), tc.wantErr)
				} else {
					b.requireSaved(t, result)
				}
				if tc.dead != (b.opened() == 1) || !tc.dead && b.subs[1].reads.Load() != 0 {
					t.Errorf("opened %d subsystems, or read the file again", b.opened())
				}
			})
		})
	}
}

func TestDownloadThroughLinkLostSubsystem(t *testing.T) {
	requireSymlinkSupport(t)
	synctest.Test(t, func(t *testing.T) {
		b := newSubsystemBench(t)
		if err := os.Symlink("file", filepath.Join(b.dir, "link")); err != nil {
			t.Fatal(err)
		}
		b.hold(t, 4*sharedBlock, ExistingReplace, "link")
		b.lose()
		b.admit()
		b.requireSaved(t, b.result(t))
	})
}

func TestConcurrentFirstTransfersShareOneSubsystem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newSubsystemBench(t)
		b.gate = make(chan error)
		b.queue(t, "file", ExistingReplace)
		b.queue(t, "file", ExistingReplace)
		synctest.Wait()
		if got := b.opened(); got != 1 {
			t.Errorf("two first transfers opened %d subsystems, want 1", got)
		}
		b.admit()
		for range 2 {
			b.requireSaved(t, b.result(t))
		}
		b.requireLive(t, 0)
	})
}

// Canceling a download holds whether the open it shares then succeeds or fails.
// The other download goes by the open alone.
func TestCanceledDownloadStaysCanceled(t *testing.T) {
	refused := errors.New("no more sessions")
	for _, tc := range []struct {
		name     string
		received int   // before the subsystem was lost, or -1 to share the first open
		canceled int   // 0 runs the open, 1 waits for it
		opened   error // how the open ends
	}{
		{"waiting for the first open", -1, 1, refused},
		{"running the first open", -1, 0, refused},
		{"running the reopen", 4 * sharedBlock, 0, refused},
		{"running the reopen, everything received", 12*sharedBlock + 17, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newSubsystemBench(t)
				var ids []uint64
				if tc.received < 0 {
					b.gate = make(chan error)
					for range 2 {
						ids = append(ids, b.queue(t, "file", ExistingReplace))
						synctest.Wait()
					}
				} else {
					ids = b.hold(t, uint64(tc.received), ExistingReplace, "file", "file")
					b.Pause(ids[1]) // so that ids[0] is the one to open
					b.lose()
					b.Resume(ids[1])
					synctest.Wait() // for ids[1] to share the open
				}
				canceled, other := ids[tc.canceled], ids[1-tc.canceled]
				b.CancelTransfer(canceled)
				synctest.Wait()
				b.settle(t, tc.opened)
				results := map[uint64]Result{}
				for range 2 {
					result := b.result(t)
					results[result.TransferID] = result
				}
				requireExists(t, b.targets[canceled], false)
				if state := snapshotOf(b.Worker, canceled).State; state != TransferCanceled || !errors.Is(results[canceled].Err, ErrCanceled) {
					t.Errorf("the canceled download ended as %v: %v", state, results[canceled].Err)
				}
				if tc.opened == nil {
					b.requireSaved(t, results[other])
				} else if state := snapshotOf(b.Worker, other).State; state != TransferFailed || !errors.Is(results[other].Err, refused) {
					t.Errorf("the other download ended as %v: %v", state, results[other].Err)
				}
			})
		})
	}
}

// A canceled download does not wait for the open another one runs: the next in
// the queue takes its place, and the page it was for learns that it ended.
func TestCanceledDownloadStopsWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newSubsystemBench(t)
		b.gate = make(chan error)
		b.queue(t, "file", ExistingReplace)
		synctest.Wait()
		var told []error
		canceled, _ := b.QueueDownloadTo("file", io.Discard, func(err error) { told = append(told, err) })
		next := b.queue(t, "file", ExistingReplace)
		synctest.Wait()
		b.CancelTransfer(canceled)
		if result := b.result(t); result.TransferID != canceled || !errors.Is(result.Err, ErrCanceled) {
			t.Errorf("download %d ended first: %v", result.TransferID, result.Err)
		}
		synctest.Wait()
		if len(told) != 1 || !errors.Is(told[0], ErrCanceled) {
			t.Errorf("the page was told %v", told)
		}
		if state := snapshotOf(b.Worker, next).State; state != TransferRunning {
			t.Errorf("the next download is %v", state)
		}
		b.admit()
		for range 2 {
			b.requireSaved(t, b.result(t))
		}
		b.requireLive(t, 0)
	})
}

// A transfer may be counted as running but get no processor until the worker has
// closed.
func TestCloseEndsLateSubsystem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newSubsystemBench(t)
		b.transferGroup.Add(1)
		b.Close()
		synctest.Wait()
		b.runTransfer(request{operation: OperationDownload, remote: "file", local: filepath.Join(t.TempDir(), "saved")})
	})
}
