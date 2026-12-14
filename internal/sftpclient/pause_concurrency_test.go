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
	"syscall"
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
	inFlight := worker.handles.inFlight
	worker.handles.mu.Unlock()
	if inFlight != 0 {
		t.Fatalf("handles inFlight=%d, want 0", inFlight)
	}
}

// cappedSlowRemote enforces a hard concurrent open-handle limit on the SFTP
// server while pacing writes so tests can deterministically pause while handles
// are open.
type cappedSlowRemote struct {
	remote
	cap   int
	delay atomic.Int64

	mu         sync.Mutex
	open       int
	maxOpen    int
	rejections int
}

type cappedSlowFile struct {
	TransferFile
	owner   *cappedSlowRemote
	writeMu sync.Mutex
	once    sync.Once
}

func (f *cappedSlowFile) Write(p []byte) (int, error) {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	if d := time.Duration(f.owner.delay.Load()); d > 0 {
		time.Sleep(d)
	}
	return f.TransferFile.Write(p)
}

func (f *cappedSlowFile) WriteAt(p []byte, off int64) (int, error) {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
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

func (f *cappedSlowFile) Close() error {
	f.once.Do(func() {
		f.owner.mu.Lock()
		f.owner.open--
		f.owner.mu.Unlock()
	})
	return f.TransferFile.Close()
}

func (r *cappedSlowRemote) OpenTransferFile(p string, flags int) (TransferFile, error) {
	r.mu.Lock()
	if r.open >= r.cap {
		r.rejections++
		r.mu.Unlock()
		return nil, fmt.Errorf("too many open files: %w", syscall.EMFILE)
	}
	r.open++
	if r.open > r.maxOpen {
		r.maxOpen = r.open
	}
	r.mu.Unlock()
	f, err := r.remote.OpenTransferFile(p, flags)
	if err != nil {
		r.mu.Lock()
		r.open--
		r.mu.Unlock()
		return nil, err
	}
	return &cappedSlowFile{TransferFile: f, owner: r}, nil
}

func (r *cappedSlowRemote) stats() (open, maxOpen, rejections int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open, r.maxOpen, r.rejections
}

func TestSmallHandleLimitPauseResumeNeverExceedsServerCap(t *testing.T) {
	const handleCap = 4
	capped := &cappedSlowRemote{cap: handleCap}
	capped.delay.Store(int64(20 * time.Millisecond))
	worker, root := newProtocolWorkerOn(t, nil, func(client remote) Remote {
		capped.remote = client
		return capped
	})
	worker.SetParallel(2)
	worker.handles = newHandleBudget(handleCap, handleCap)

	payload := bytes.Repeat([]byte("H"), 6*uploadChunkSize)
	base := t.TempDir()
	makeDir := func(name string, files int) string {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < files; i++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f-%02d.bin", i)), payload, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	dirA := makeDir("cap-a", 8)
	dirB := makeDir("cap-b", 6)

	idA, ok := worker.QueueUpload(dirA, "cap-a", true, ExistingReplace)
	if !ok {
		t.Fatal("queue cap-a failed")
	}
	// Wait until transfer A fills the server's 4-handle cap.
	waitFor(t, "transfer A fills handle cap", func() bool {
		open, _, _ := capped.stats()
		return open == handleCap
	})

	// Pause A: it must close its remote handles and release real handleBudget
	// capacity so transfer B can run and complete WHILE A remains paused,
	// without ever exceeding the server's 4-handle cap.
	if !worker.Pause(idA) {
		t.Fatal("pause(A) failed")
	}
	waitFor(t, "paused transfer A closes its remote handles", func() bool {
		open, _, _ := capped.stats()
		return open == 0
	})

	capped.delay.Store(0)
	idB, ok := worker.QueueUpload(dirB, "cap-b", true, ExistingReplace)
	if !ok {
		t.Fatal("queue cap-b failed")
	}
	resB := waitResult(t, worker)
	if resB.TransferID != idB || resB.Err != nil {
		t.Fatalf("transfer B did not complete while A remained paused: %+v", resB)
	}
	if state := snapshotOf(worker, idA).State; state != TransferPaused {
		t.Fatalf("transfer A state = %v, want TransferPaused", state)
	}
	if _, maxOpen, rejections := capped.stats(); maxOpen > handleCap || rejections != 0 {
		t.Fatalf("while A paused and B completed: maxOpen=%d (cap %d), rejections=%d", maxOpen, handleCap, rejections)
	}

	// Resume A; it must reopen its partial files at the confirmed offsets and
	// complete cleanly without ever exceeding the server's handle cap.
	if !worker.Resume(idA) {
		t.Fatal("resume(A) failed")
	}
	resA := waitResult(t, worker)
	if resA.TransferID != idA || resA.Err != nil {
		t.Fatalf("resumed transfer A failed: %+v", resA)
	}

	open, maxOpen, rejections := capped.stats()
	if open != 0 || maxOpen > handleCap || rejections != 0 {
		t.Fatalf("after resume: open=%d maxOpen=%d (cap %d) rejections=%d", open, maxOpen, handleCap, rejections)
	}
	for _, pair := range [][2]string{{"cap-a", "f-07.bin"}, {"cap-b", "f-05.bin"}} {
		got, err := os.ReadFile(filepath.Join(root, pair[0], pair[1]))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("%s/%s mismatch: err=%v len=%d", pair[0], pair[1], err, len(got))
		}
	}
	if got := worker.largeUploads.inUse(); got != 0 {
		t.Fatalf("largeUploads.inUse() = %d, want 0", got)
	}
	worker.handles.mu.Lock()
	inFlight := worker.handles.inFlight
	worker.handles.mu.Unlock()
	if inFlight != 0 {
		t.Fatalf("handles inFlight=%d, want 0", inFlight)
	}
}

func TestSmallHandleLimitPauseAndCancelReleasesHandlesForWaitingTransfer(t *testing.T) {
	const handleCap = 4
	capped := &cappedSlowRemote{cap: handleCap}
	capped.delay.Store(int64(20 * time.Millisecond))
	worker, root := newProtocolWorkerOn(t, nil, func(client remote) Remote {
		capped.remote = client
		return capped
	})
	worker.SetParallel(2)
	worker.handles = newHandleBudget(handleCap, handleCap)

	payload := bytes.Repeat([]byte("C"), 6*uploadChunkSize)
	base := t.TempDir()
	makeDir := func(name string, files int) string {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < files; i++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f-%02d.bin", i)), payload, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	dirA := makeDir("cancel-a", 8)
	dirB := makeDir("cancel-b", 6)

	idA, ok := worker.QueueUpload(dirA, "cancel-a", true, ExistingReplace)
	if !ok {
		t.Fatal("queue cancel-a failed")
	}
	waitFor(t, "transfer A fills handle cap", func() bool {
		open, _, _ := capped.stats()
		return open == handleCap
	})

	if !worker.Pause(idA) {
		t.Fatal("pause(A) failed")
	}
	waitFor(t, "paused transfer A closes its remote handles", func() bool {
		open, _, _ := capped.stats()
		return open == 0
	})

	// Start B while A stays paused; B must complete without exceeding cap.
	capped.delay.Store(0)
	idB, ok := worker.QueueUpload(dirB, "cancel-b", true, ExistingReplace)
	if !ok {
		t.Fatal("queue cancel-b failed")
	}
	resB := waitResult(t, worker)
	if resB.TransferID != idB || resB.Err != nil {
		t.Fatalf("transfer B failed while A paused: %+v", resB)
	}

	// Cancel paused transfer A: it settles as ErrCanceled and cleans up partials.
	if !worker.CancelTransfer(idA) {
		t.Fatal("cancel(A) failed")
	}
	resA := waitResult(t, worker)
	if resA.TransferID != idA || !errors.Is(resA.Err, ErrCanceled) {
		t.Fatalf("canceled transfer A result = %+v, want ErrCanceled", resA)
	}
	if partials, err := filepath.Glob(filepath.Join(root, "cancel-a", ".motty.*.part")); err != nil || len(partials) != 0 {
		t.Fatalf("paused+canceled transfer A leaked partial files: %v (err=%v)", partials, err)
	}

	open, maxOpen, rejections := capped.stats()
	if open != 0 || maxOpen > handleCap || rejections != 0 {
		t.Fatalf("after cancel cleanup: open=%d maxOpen=%d (cap %d) rejections=%d", open, maxOpen, handleCap, rejections)
	}
	if got, err := os.ReadFile(filepath.Join(root, "cancel-b", "f-05.bin")); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("cancel-b/f-05.bin mismatch: err=%v len=%d", err, len(got))
	}
	if got := worker.largeUploads.inUse(); got != 0 {
		t.Fatalf("largeUploads.inUse() = %d, want 0", got)
	}
	worker.handles.mu.Lock()
	inFlight := worker.handles.inFlight
	worker.handles.mu.Unlock()
	if inFlight != 0 {
		t.Fatalf("handles inFlight=%d, want 0", inFlight)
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
