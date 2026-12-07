package sftpclient

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

type specialFileRemote struct {
	entries    map[string][]os.FileInfo
	stats      map[string]os.FileInfo
	openBlock  chan struct{}
	openCalled atomic.Bool
}

func (r *specialFileRemote) Getwd() (string, error) { return "/", nil }
func (r *specialFileRemote) ReadDir(dir string) ([]os.FileInfo, error) {
	return r.entries[path.Clean(dir)], nil
}
func (r *specialFileRemote) Open(string) (io.ReadCloser, error) { return nil, os.ErrNotExist }
func (r *specialFileRemote) Close() error                       { return nil }
func (r *specialFileRemote) Lstat(name string) (os.FileInfo, error) {
	if info, ok := r.stats[path.Clean(name)]; ok {
		return info, nil
	}
	return nil, os.ErrNotExist
}
func (r *specialFileRemote) OpenTransferFile(name string, _ int) (TransferFile, error) {
	r.openCalled.Store(true)
	if r.openBlock != nil {
		<-r.openBlock
	}
	return nil, os.ErrInvalid
}
func (r *specialFileRemote) Mkdir(string) error               { return nil }
func (r *specialFileRemote) Rename(string, string) error      { return nil }
func (r *specialFileRemote) PosixRename(string, string) error { return nil }
func (r *specialFileRemote) Remove(string) error              { return nil }
func (r *specialFileRemote) Chmod(string, os.FileMode) error  { return nil }

func TestFolderDownloadRejectsRemoteSpecialFiles(t *testing.T) {
	cases := []struct {
		name string
		mode os.FileMode
	}{
		{name: "fifo", mode: os.ModeNamedPipe | 0o600},
		{name: "socket", mode: os.ModeSocket | 0o755},
		{name: "device", mode: os.ModeDevice | os.ModeCharDevice | 0o600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			block := make(chan struct{})
			defer close(block)
			remote := &specialFileRemote{
				stats: map[string]os.FileInfo{
					"/hs": fakeInfo{name: "hs", mode: os.ModeDir | 0o755},
				},
				entries: map[string][]os.FileInfo{
					"/hs": {
						fakeInfo{name: tc.name, mode: tc.mode, size: 0},
					},
				},
				openBlock: block,
			}
			worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
			defer worker.Close()

			id, queued := worker.QueueDownload("/hs", filepath.Join(t.TempDir(), "hs"), true, ExistingReplace)
			if !queued {
				t.Fatal("download was not queued")
			}
			select {
			case result := <-worker.Results():
				if result.TransferID != id {
					t.Fatalf("result id = %d, want %d", result.TransferID, id)
				}
				if result.Err == nil || !strings.Contains(result.Err.Error(), "unsupported remote file type") {
					t.Fatalf("download err = %v, want unsupported remote file type", result.Err)
				}
				if remote.openCalled.Load() {
					t.Fatal("download attempted to open special file instead of rejecting it during scan")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("folder download hung on remote special file")
			}
		})
	}

	t.Run("root fifo", func(t *testing.T) {
		block := make(chan struct{})
		defer close(block)
		remote := &specialFileRemote{
			stats: map[string]os.FileInfo{
				"/pipe": fakeInfo{name: "pipe", mode: os.ModeNamedPipe | 0o600},
			},
			openBlock: block,
		}
		worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
		defer worker.Close()

		id, queued := worker.QueueDownload("/pipe", filepath.Join(t.TempDir(), "pipe"), false, ExistingReplace)
		if !queued {
			t.Fatal("download was not queued")
		}
		select {
		case result := <-worker.Results():
			if result.TransferID != id {
				t.Fatalf("result id = %d, want %d", result.TransferID, id)
			}
			if result.Err == nil || !strings.Contains(result.Err.Error(), "unsupported remote file type") {
				t.Fatalf("download err = %v, want unsupported remote file type", result.Err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("single-file download hung on remote FIFO")
		}
	})
}

type scanControlRemote struct {
	mu           sync.Mutex
	entries      map[string][]os.FileInfo
	stats        map[string]os.FileInfo
	onReadDir    func(dir string)
	readDirCalls atomic.Int32
	inFlight     atomic.Int32
	maxInFlight  atomic.Int32
}

func (r *scanControlRemote) Getwd() (string, error) { return "/", nil }
func (r *scanControlRemote) ReadDir(dir string) ([]os.FileInfo, error) {
	clean := path.Clean(dir)
	r.readDirCalls.Add(1)
	cur := r.inFlight.Add(1)
	for {
		prev := r.maxInFlight.Load()
		if cur <= prev || r.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer r.inFlight.Add(-1)
	if r.onReadDir != nil {
		r.onReadDir(clean)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[clean], nil
}
func (r *scanControlRemote) Open(string) (io.ReadCloser, error) { return nil, os.ErrNotExist }
func (r *scanControlRemote) Close() error                       { return nil }
func (r *scanControlRemote) Lstat(name string) (os.FileInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if info, ok := r.stats[path.Clean(name)]; ok {
		return info, nil
	}
	return nil, os.ErrNotExist
}
func (r *scanControlRemote) OpenTransferFile(string, int) (TransferFile, error) {
	return nil, os.ErrNotExist
}
func (r *scanControlRemote) Mkdir(string) error               { return nil }
func (r *scanControlRemote) Rename(string, string) error      { return nil }
func (r *scanControlRemote) PosixRename(string, string) error { return nil }
func (r *scanControlRemote) Remove(string) error              { return nil }
func (r *scanControlRemote) Chmod(string, os.FileMode) error  { return nil }

func TestFolderDownloadScanRespectsCancel(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	remote := &scanControlRemote{
		stats: map[string]os.FileInfo{
			"/hs":    fakeInfo{name: "hs", mode: os.ModeDir | 0o755},
			"/other": fakeInfo{name: "other", mode: os.ModeDir | 0o755},
		},
		entries: map[string][]os.FileInfo{
			"/hs": {
				fakeInfo{name: "sub1", mode: os.ModeDir | 0o755},
				fakeInfo{name: "sub2", mode: os.ModeDir | 0o755},
			},
			"/hs/sub1": {
				fakeInfo{name: "deep", mode: os.ModeDir | 0o755},
			},
			"/hs/sub1/deep": {},
			"/hs/sub2":      {},
			"/other":        {},
		},
		onReadDir: func(dir string) {
			if dir == "/hs" {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-release
			}
			if dir == "/other" {
				<-release
			}
		},
	}

	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	worker.SetParallel(2)
	defer worker.Close()

	// Keep a second transfer active so CancelTransfer does not tear down the subsystem.
	otherID, ok := worker.QueueDownload("/other", filepath.Join(t.TempDir(), "other"), true, ExistingReplace)
	if !ok {
		t.Fatal("second download was not queued")
	}
	id, ok := worker.QueueDownload("/hs", filepath.Join(t.TempDir(), "hs"), true, ExistingReplace)
	if !ok {
		t.Fatal("target download was not queued")
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("scan never started")
	}

	if !worker.CancelTransfer(id) {
		t.Fatal("CancelTransfer returned false")
	}
	close(release)

	var canceledResult Result
	seen := 0
	for seen < 2 {
		select {
		case res := <-worker.Results():
			seen++
			if res.TransferID == id {
				canceledResult = res
			}
			_ = otherID
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for transfer results")
		}
	}
	if !errors.Is(canceledResult.Err, ErrCanceled) {
		t.Fatalf("canceled scan err = %v, want ErrCanceled", canceledResult.Err)
	}
	// Only /hs and /other should have been read; subdirectories of /hs must not be scanned after cancel.
	if calls := remote.readDirCalls.Load(); calls > 2 {
		t.Fatalf("ReadDir called %d times after cancel, want <= 2", calls)
	}
}

func TestFolderDownloadScanReadsSiblingsConcurrently(t *testing.T) {
	const wantParallel = 4
	var wg sync.WaitGroup
	wg.Add(wantParallel)
	allArrived := make(chan struct{})
	go func() {
		wg.Wait()
		close(allArrived)
	}()

	siblings := make([]os.FileInfo, 0, wantParallel)
	entries := map[string][]os.FileInfo{}
	for i := 0; i < wantParallel; i++ {
		name := "sub" + string(rune('a'+i))
		siblings = append(siblings, fakeInfo{name: name, mode: os.ModeDir | 0o755})
		entries["/hs/"+name] = nil
	}
	entries["/hs"] = siblings

	remote := &scanControlRemote{
		stats: map[string]os.FileInfo{
			"/hs": fakeInfo{name: "hs", mode: os.ModeDir | 0o755},
		},
		entries: entries,
		onReadDir: func(dir string) {
			if strings.HasPrefix(dir, "/hs/sub") {
				wg.Done()
				select {
				case <-allArrived:
				case <-time.After(500 * time.Millisecond):
				}
			}
		},
	}

	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	id, queued := worker.QueueDownload("/hs", filepath.Join(t.TempDir(), "hs"), true, ExistingReplace)
	if !queued {
		t.Fatal("download was not queued")
	}
	select {
	case res := <-worker.Results():
		if res.TransferID != id || res.Err != nil {
			t.Fatalf("download result = %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent scan timed out")
	}
	if maxSeen := remote.maxInFlight.Load(); maxSeen < wantParallel {
		t.Fatalf("max concurrent ReadDir = %d, want >= %d", maxSeen, wantParallel)
	}
}

func TestFolderDownloadScanRespectsPauseAndResume(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	childRead := make(chan struct{}, 1)
	remote := &scanControlRemote{
		stats: map[string]os.FileInfo{
			"/hs": fakeInfo{name: "hs", mode: os.ModeDir | 0o755},
		},
		entries: map[string][]os.FileInfo{
			"/hs": {
				fakeInfo{name: "sub", mode: os.ModeDir | 0o755},
			},
			"/hs/sub": {},
		},
		onReadDir: func(dir string) {
			switch dir {
			case "/hs":
				select {
				case entered <- struct{}{}:
				default:
				}
				<-release
			case "/hs/sub":
				select {
				case childRead <- struct{}{}:
				default:
				}
			}
		},
	}

	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	id, ok := worker.QueueDownload("/hs", filepath.Join(t.TempDir(), "hs"), true, ExistingReplace)
	if !ok {
		t.Fatal("download was not queued")
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("scan never started")
	}

	if !worker.Pause(id) {
		t.Fatal("Pause returned false")
	}
	close(release)

	select {
	case <-childRead:
		t.Fatal("scan advanced into child directory while paused")
	case <-time.After(100 * time.Millisecond):
	}

	if !worker.Resume(id) {
		t.Fatal("Resume returned false")
	}
	select {
	case res := <-worker.Results():
		if res.TransferID != id || res.Err != nil {
			t.Fatalf("resumed download result = %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resumed download timed out")
	}
}

type serialOnlyScanRemote struct {
	scanControlRemote
}

func (r *serialOnlyScanRemote) ReadDir(dir string) ([]os.FileInfo, error) {
	cur := r.inFlight.Add(1)
	defer r.inFlight.Add(-1)
	if cur > 1 {
		return nil, &sftp.StatusError{Code: uint32(sftp.ErrSSHFxFailure)}
	}
	time.Sleep(15 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[path.Clean(dir)], nil
}

func TestFolderDownloadScanFallsBackToSerialOnConcurrentFailure(t *testing.T) {
	remote := &serialOnlyScanRemote{
		scanControlRemote: scanControlRemote{
			stats: map[string]os.FileInfo{
				"/hs": fakeInfo{name: "hs", mode: os.ModeDir | 0o755},
			},
			entries: map[string][]os.FileInfo{
				"/hs": {
					fakeInfo{name: "a", mode: os.ModeDir | 0o755},
					fakeInfo{name: "b", mode: os.ModeDir | 0o755},
					fakeInfo{name: "c", mode: os.ModeDir | 0o755},
					fakeInfo{name: "d", mode: os.ModeDir | 0o755},
				},
				"/hs/a": {},
				"/hs/b": {},
				"/hs/c": {},
				"/hs/d": {},
			},
		},
	}

	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	local := filepath.Join(t.TempDir(), "hs")
	id, ok := worker.QueueDownload("/hs", local, true, ExistingReplace)
	if !ok {
		t.Fatal("download was not queued")
	}
	select {
	case res := <-worker.Results():
		if res.TransferID != id || res.Err != nil {
			t.Fatalf("serial fallback result = %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serial fallback download timed out")
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		if info, err := os.Stat(filepath.Join(local, name)); err != nil || !info.IsDir() {
			t.Fatalf("serial fallback left %s out of the download: %v", name, err)
		}
	}
	if !worker.isSerial(worker.snapshot()) {
		t.Fatal("the server that refused concurrent listings was not latched serial")
	}
}
