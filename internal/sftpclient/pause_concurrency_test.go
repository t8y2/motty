package sftpclient

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowWriteRemote delays WriteAt/Write per file so large file uploads stay in
// flight long enough to exercise pause, resume, and slot fairness
// deterministically.
type slowWriteRemote struct {
	remote
	delay atomic.Int64 // nanoseconds
}

type slowWriteFile struct {
	TransferFile
	owner *slowWriteRemote
	mu    sync.Mutex
}

func (f *slowWriteFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := time.Duration(f.owner.delay.Load()); d > 0 {
		time.Sleep(d)
	}
	return f.TransferFile.Write(p)
}

func (f *slowWriteFile) WriteAt(p []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := time.Duration(f.owner.delay.Load()); d > 0 {
		time.Sleep(d)
	}
	if wa, ok := f.TransferFile.(interface {
		WriteAt([]byte, int64) (int, error)
	}); ok {
		return wa.WriteAt(p, off)
	}
	return f.TransferFile.Write(p)
}

func (r *slowWriteRemote) OpenTransferFile(p string, flags int) (TransferFile, error) {
	f, err := r.remote.OpenTransferFile(p, flags)
	if err != nil {
		return nil, err
	}
	return &slowWriteFile{TransferFile: f, owner: r}, nil
}

func TestPausedFolderUploadsYieldLargeSlotsAndResumeCleanly(t *testing.T) {
	slow := &slowWriteRemote{}
	slow.delay.Store(int64(20 * time.Millisecond))
	worker, root := newProtocolWorkerOn(t, nil, func(client remote) Remote {
		slow.remote = client
		return slow
	})
	worker.SetParallel(4)

	// Four folders, each with 12 files > uploadChunkSize so they contend on
	// worker.largeUploads (capacity 8) and stay mid-transfer when paused.
	payload := bytes.Repeat([]byte("A"), 6*uploadChunkSize)
	base := t.TempDir()
	var ids []uint64
	for d := 0; d < 4; d++ {
		dir := filepath.Join(base, fmt.Sprintf("dir-%d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < 12; f++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f-%02d.bin", f)), payload, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		id, ok := worker.QueueUpload(dir, fmt.Sprintf("dir-%d", d), true, ExistingReplace)
		if !ok {
			t.Fatalf("queue dir-%d failed", d)
		}
		ids = append(ids, id)
	}

	// Fairness: all 4 concurrent folders should make progress instead of the
	// first folder monopolizing all 8 largeUploads slots.
	waitFor(t, "all 4 folders running with progress", func() bool {
		for _, id := range ids {
			snap := snapshotOf(worker, id)
			if snap.State != TransferRunning || snap.BytesDone == 0 {
				return false
			}
		}
		return true
	})

	// Pause all 4 folders, then resume only folder 3 while 0..2 stay paused.
	for _, id := range ids {
		if !worker.Pause(id) {
			t.Fatalf("pause(%d) failed", id)
		}
	}
	slow.delay.Store(0)
	time.Sleep(40 * time.Millisecond)
	if !worker.Resume(ids[3]) {
		t.Fatalf("resume(%d) failed", ids[3])
	}

	results := make(chan Result, 4)
	go func() {
		for res := range worker.Results() {
			results <- res
		}
	}()

	select {
	case res := <-results:
		if res.TransferID != ids[3] || res.Err != nil {
			t.Fatalf("expected folder 3 to complete first, got %+v", res)
		}
	case <-time.After(5 * time.Second):
		snap := snapshotOf(worker, ids[3])
		t.Fatalf("folder 3 starved while folders 0..2 paused: state=%v bytes=%d/%d files=%d/%d bps=%d",
			snap.State, snap.BytesDone, snap.BytesTotal, snap.FilesDone, snap.FilesTotal, snap.BytesPerSecond)
	}

	// Resume the remaining paused folders and verify every folder completes.
	for _, id := range ids[:3] {
		if !worker.Resume(id) {
			t.Fatalf("resume(%d) failed", id)
		}
	}
	completed := map[uint64]bool{ids[3]: true}
	deadline := time.After(8 * time.Second)
	for len(completed) < 4 {
		select {
		case res := <-results:
			if res.Err != nil {
				t.Fatalf("folder %d failed: %v", res.TransferID, res.Err)
			}
			completed[res.TransferID] = true
		case <-deadline:
			t.Fatalf("timed out waiting for resumed folders; completed=%v", completed)
		}
	}

	// Verify content and zero leaked slots.
	for d := 0; d < 4; d++ {
		got, err := os.ReadFile(filepath.Join(root, fmt.Sprintf("dir-%d", d), "f-11.bin"))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("dir-%d/f-11.bin mismatch: err=%v len=%d", d, err, len(got))
		}
	}
	if got := worker.largeUploads.inUse(); got != 0 {
		t.Fatalf("largeUploads.inUse() = %d, want 0", got)
	}
	worker.handles.mu.Lock()
	inFlight, paused := worker.handles.inFlight, worker.handles.paused
	worker.handles.mu.Unlock()
	if inFlight != 0 || paused != 0 {
		t.Fatalf("handles inFlight=%d paused=%d, want 0, 0", inFlight, paused)
	}
}

func TestPausedTransfersYieldHandleBudgetAndCleanUpOnCancel(t *testing.T) {
	slow := &slowWriteRemote{}
	slow.delay.Store(int64(15 * time.Millisecond))
	worker, _ := newProtocolWorkerOn(t, nil, func(client remote) Remote {
		slow.remote = client
		return slow
	})
	worker.SetParallel(2)
	// Constrain handle budget so a single paused folder can fill it completely.
	worker.handles = newHandleBudget(4, 4)

	payload := bytes.Repeat([]byte("B"), 3*uploadChunkSize)
	base := t.TempDir()
	var ids []uint64
	for d := 0; d < 2; d++ {
		dir := filepath.Join(base, fmt.Sprintf("hdir-%d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < 6; f++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f-%02d.bin", f)), payload, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		id, ok := worker.QueueUpload(dir, fmt.Sprintf("hdir-%d", d), true, ExistingReplace)
		if !ok {
			t.Fatalf("queue hdir-%d failed", d)
		}
		ids = append(ids, id)
	}

	waitFor(t, "both folders running", func() bool {
		return snapshotOf(worker, ids[0]).State == TransferRunning && snapshotOf(worker, ids[1]).State == TransferRunning
	})

	// Pause folder 0; folder 1 must complete even though folder 0 holds open handles.
	worker.Pause(ids[0])
	res := waitResult(t, worker)
	if res.TransferID != ids[1] || res.Err != nil {
		t.Fatalf("folder 1 result = %+v, want success", res)
	}

	// Cancel paused folder 0 and verify budgets return to zero.
	worker.CancelTransfer(ids[0])
	res = waitResult(t, worker)
	if res.TransferID != ids[0] || !errors.Is(res.Err, ErrCanceled) {
		t.Fatalf("canceled folder 0 result = %+v, want ErrCanceled", res)
	}
	if got := worker.largeUploads.inUse(); got != 0 {
		t.Fatalf("largeUploads.inUse() = %d, want 0", got)
	}
	worker.handles.mu.Lock()
	inFlight, paused := worker.handles.inFlight, worker.handles.paused
	worker.handles.mu.Unlock()
	if inFlight != 0 || paused != 0 {
		t.Fatalf("handles inFlight=%d paused=%d, want 0, 0", inFlight, paused)
	}
}

func TestSerialProbeIgnoresPausedTransfers(t *testing.T) {
	remote := newGateRemote(2, "a", "b")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	worker.SetParallel(2)

	dir := t.TempDir()
	a, _ := worker.QueueDownload("/a", filepath.Join(dir, "a"), false, ExistingReplace)
	b, _ := worker.QueueDownload("/b", filepath.Join(dir, "b"), false, ExistingReplace)
	waitFor(t, "both executing", func() bool {
		return snapshotOf(worker, a).State == TransferRunning && snapshotOf(worker, b).State == TransferRunning
	})

	// Pause transfer a; transfer b must be able to acquire the serial probe slot
	// without deadlocking on paused transfer a.
	if !worker.Pause(a) {
		t.Fatal("pause(a) failed")
	}
	gen := worker.snapshot()
	acquired := make(chan bool, 1)
	go func() {
		ok := worker.acquireSerialSlot(gen, b)
		if ok {
			worker.finishSerialProbe(b)
		}
		acquired <- ok
	}()
	select {
	case ok := <-acquired:
		if !ok {
			t.Fatal("acquireSerialSlot(b) returned false while a was paused")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("acquireSerialSlot(b) deadlocked waiting on paused transfer a")
	}

	worker.Resume(a)
	remote.release("a", 2)
	remote.release("b", 2)
	for range 2 {
		if res := waitResult(t, worker); res.Err != nil {
			t.Fatalf("result = %+v", res)
		}
	}
}

type throttledConn struct {
	net.Conn
	delay *atomic.Int64
}

func (c *throttledConn) Read(p []byte) (int, error) {
	if d := time.Duration(c.delay.Load()); d > 0 {
		time.Sleep(d)
	}
	return c.Conn.Read(p)
}

func TestOrderedSFTPUploadPauseResumeDoesNotStarve(t *testing.T) {
	var delay atomic.Int64
	delay.Store(int64(2 * time.Millisecond))
	worker, root := newProtocolWorkerOn(t, func(conn net.Conn) net.Conn {
		return &throttledConn{Conn: conn, delay: &delay}
	}, nil)
	worker.SetParallel(4)

	// Uses the real *sftp.File (ReadFromWithConcurrency / orderedUploadReader)
	// with 4 concurrent folder uploads contending on largeUploads.
	payload := bytes.Repeat([]byte("S"), 4*uploadChunkSize)
	base := t.TempDir()
	var ids []uint64
	for d := 0; d < 4; d++ {
		dir := filepath.Join(base, fmt.Sprintf("sftp-dir-%d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < 10; f++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f-%02d.bin", f)), payload, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		id, ok := worker.QueueUpload(dir, fmt.Sprintf("sftp-dir-%d", d), true, ExistingReplace)
		if !ok {
			t.Fatalf("queue sftp-dir-%d failed", d)
		}
		ids = append(ids, id)
	}

	waitFor(t, "all 4 SFTP folders running with progress", func() bool {
		for _, id := range ids {
			snap := snapshotOf(worker, id)
			if snap.State != TransferRunning || snap.BytesDone == 0 {
				return false
			}
		}
		return true
	})

	for _, id := range ids {
		if !worker.Pause(id) {
			t.Fatalf("pause(%d) failed", id)
		}
	}
	delay.Store(0)
	time.Sleep(40 * time.Millisecond)
	if !worker.Resume(ids[3]) {
		t.Fatalf("resume(%d) failed", ids[3])
	}

	results := make(chan Result, 4)
	go func() {
		for res := range worker.Results() {
			results <- res
		}
	}()

	select {
	case res := <-results:
		if res.TransferID != ids[3] || res.Err != nil {
			t.Fatalf("expected sftp-dir-3 to finish first, got %+v", res)
		}
	case <-time.After(5 * time.Second):
		snap := snapshotOf(worker, ids[3])
		t.Fatalf("sftp-dir-3 starved while 0..2 paused: state=%v bytes=%d/%d files=%d/%d bps=%d",
			snap.State, snap.BytesDone, snap.BytesTotal, snap.FilesDone, snap.FilesTotal, snap.BytesPerSecond)
	}

	for _, id := range ids[:3] {
		if !worker.Resume(id) {
			t.Fatalf("resume(%d) failed", id)
		}
	}
	completed := map[uint64]bool{ids[3]: true}
	deadline := time.After(8 * time.Second)
	for len(completed) < 4 {
		select {
		case res := <-results:
			if res.Err != nil {
				t.Fatalf("folder %d failed: %v", res.TransferID, res.Err)
			}
			completed[res.TransferID] = true
		case <-deadline:
			t.Fatalf("timed out waiting for resumed SFTP folders; completed=%v", completed)
		}
	}

	for d := 0; d < 4; d++ {
		got, err := os.ReadFile(filepath.Join(root, fmt.Sprintf("sftp-dir-%d", d), "f-09.bin"))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("sftp-dir-%d/f-09.bin mismatch: err=%v len=%d", d, err, len(got))
		}
	}
	if got := worker.largeUploads.inUse(); got != 0 {
		t.Fatalf("largeUploads.inUse() = %d, want 0", got)
	}
}
