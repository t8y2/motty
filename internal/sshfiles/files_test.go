package sshfiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/sftpclient"
)

type fakeEndpointRemote struct {
	cwd      string
	files    map[string]string
	entries  []os.FileInfo
	wdErr    error
	dirErr   error
	wdCalls  atomic.Int32
	dirCalls atomic.Int32
	closed   bool
	openFn   func(path string) (io.ReadCloser, error)
}

type fakeFileInfo struct {
	name string
	size int64
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() fs.FileMode  { return 0o644 }
func (f fakeFileInfo) ModTime() time.Time { return time.Unix(1700000000, 0) }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

func (r *fakeEndpointRemote) Getwd() (string, error) {
	r.wdCalls.Add(1)
	return r.cwd, r.wdErr
}
func (r *fakeEndpointRemote) ReadDir(string) ([]os.FileInfo, error) {
	r.dirCalls.Add(1)
	if r.dirErr != nil {
		return nil, r.dirErr
	}
	return r.entries, nil
}
func (r *fakeEndpointRemote) Open(path string) (io.ReadCloser, error) {
	if r.openFn != nil {
		return r.openFn(path)
	}
	if body, ok := r.files[path]; ok {
		return io.NopCloser(strings.NewReader(body)), nil
	}
	return nil, os.ErrNotExist
}
func (r *fakeEndpointRemote) Close() error {
	r.closed = true
	return nil
}

func TestRemotesShareEndpointIdentityUnknownFallsBackToListing(t *testing.T) {
	sameA := &fakeEndpointRemote{cwd: "/home/user", entries: []os.FileInfo{fakeFileInfo{name: "notes.txt", size: 5}}}
	sameB := &fakeEndpointRemote{cwd: "/home/user", entries: []os.FileInfo{fakeFileInfo{name: "notes.txt", size: 5}}}
	same, idA, idB := remotesShareEndpointIdentity(sameA, sameB)
	if !same || idA != "" || idB != "" {
		t.Fatalf("expected unknown identity with matching cwd/entries to match, got same=%v idA=%q idB=%q", same, idA, idB)
	}

	diffDir := &fakeEndpointRemote{cwd: "/root", entries: sameA.entries}
	if same, _, _ := remotesShareEndpointIdentity(sameA, diffDir); same {
		t.Fatal("expected unknown identity with different cwd to return false")
	}

	diffEntries := &fakeEndpointRemote{cwd: "/home/user", entries: []os.FileInfo{fakeFileInfo{name: "other.txt", size: 1}}}
	if same, _, _ := remotesShareEndpointIdentity(sameA, diffEntries); same {
		t.Fatal("expected unknown identity with different entries to return false")
	}

	wdErr := &fakeEndpointRemote{cwd: "/home/user", wdErr: errors.New("timeout")}
	if same, _, _ := remotesShareEndpointIdentity(sameA, wdErr); !same {
		t.Fatal("expected unknown identity with Getwd error to keep dedicated transport")
	}
}

func TestRemotesShareEndpointIdentityMismatchRejects(t *testing.T) {
	hostA := &fakeEndpointRemote{
		cwd: "/home/user",
		files: map[string]string{
			"/proc/sys/kernel/random/boot_id": "boot-a",
			"/etc/machine-id":                 "machine-a",
		},
	}
	hostB := &fakeEndpointRemote{
		cwd: "/home/user",
		files: map[string]string{
			"/proc/sys/kernel/random/boot_id": "boot-b",
			"/etc/machine-id":                 "machine-b",
		},
	}
	if same, idA, idB := remotesShareEndpointIdentity(hostA, hostB); same || idA == "" || idB == "" || idA == idB {
		t.Fatalf("expected different host identities to short-circuit false, got same=%v idA=%q idB=%q", same, idA, idB)
	}
	if hostA.wdCalls.Load() != 0 || hostB.wdCalls.Load() != 0 || hostA.dirCalls.Load() != 0 || hostB.dirCalls.Load() != 0 {
		t.Fatalf("expected Getwd/ReadDir skipped on identity mismatch, got wd=(%d,%d) dir=(%d,%d)",
			hostA.wdCalls.Load(), hostB.wdCalls.Load(), hostA.dirCalls.Load(), hostB.dirCalls.Load())
	}

	unknown := &fakeEndpointRemote{cwd: "/home/user"}
	if same, _, _ := remotesShareEndpointIdentity(hostA, unknown); same {
		t.Fatal("expected mixed known/unknown host identities to return false")
	}

	hostAClone := &fakeEndpointRemote{
		cwd: "/home/user",
		files: map[string]string{
			"/proc/sys/kernel/random/boot_id": "boot-a",
			"/etc/machine-id":                 "machine-a",
		},
	}
	if same, idA, idB := remotesShareEndpointIdentity(hostA, hostAClone); !same || idA == "" || idA != idB {
		t.Fatalf("expected matching host identities to match, got same=%v idA=%q idB=%q", same, idA, idB)
	}
}

func TestResolveFileEndpointTransientPrimaryError(t *testing.T) {
	primary := &ssh.Client{}
	dedicatedClient := &ssh.Client{}
	dedicated := &fakeEndpointRemote{cwd: "/home/user"}
	reopened := &fakeEndpointRemote{cwd: "/home/user"}
	calls := 0
	open := func(_ context.Context, c *ssh.Client) (sftpclient.Remote, error) {
		if c == primary {
			return nil, errors.New("temporary timeout")
		}
		calls++
		return reopened, nil
	}
	gotClient, gotRemote, primaryUnavailable, _, _, _, err := resolveFileEndpointWithIdentity(context.Background(), open, primary, dedicatedClient, dedicated)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotClient != dedicatedClient || gotRemote != reopened {
		t.Fatalf("expected reopened dedicated transport, got client=%p remote=%v", gotClient, gotRemote)
	}
	if primaryUnavailable {
		t.Fatal("transient primary error must not latch primaryUnavailable=true")
	}
	if calls != 1 {
		t.Fatalf("expected dedicated reopen once, got %d", calls)
	}
}

func TestResolveFileEndpointWrappedDeadlineDoesNotRetryPrimary(t *testing.T) {
	primary := &ssh.Client{}
	dedicatedClient := &ssh.Client{}
	dedicated := &fakeEndpointRemote{cwd: "/home/user"}
	primaryCalls := 0
	dedicatedCalls := 0
	open := func(_ context.Context, c *ssh.Client) (sftpclient.Remote, error) {
		if c == primary {
			primaryCalls++
			return nil, fmt.Errorf("sftp: start subsystem: %w", context.DeadlineExceeded)
		}
		dedicatedCalls++
		return dedicated, nil
	}
	gotClient, gotRemote, primaryUnavailable, _, _, _, err := resolveFileEndpointWithIdentity(context.Background(), open, primary, dedicatedClient, dedicated)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotClient != dedicatedClient || gotRemote != dedicated {
		t.Fatalf("expected dedicated transport kept intact, got client=%p remote=%v", gotClient, gotRemote)
	}
	if dedicated.closed {
		t.Fatal("dedicated transport must not be closed when primary probe times out")
	}
	if primaryUnavailable {
		t.Fatal("timed-out primary probe must not latch primaryUnavailable=true")
	}
	if primaryCalls != 1 {
		t.Fatalf("expected single primary probe attempt, got %d", primaryCalls)
	}
	if dedicatedCalls != 0 {
		t.Fatalf("expected no dedicated reopen, got %d", dedicatedCalls)
	}
}

func TestResolveFileEndpointCanceledPrimaryDoesNotRetry(t *testing.T) {
	primary := &ssh.Client{}
	dedicatedClient := &ssh.Client{}
	dedicated := &fakeEndpointRemote{cwd: "/home/user"}
	primaryCalls := 0
	open := func(_ context.Context, c *ssh.Client) (sftpclient.Remote, error) {
		if c == primary {
			primaryCalls++
			return nil, fmt.Errorf("sftp: start subsystem: %w", context.Canceled)
		}
		return dedicated, nil
	}
	_, _, _, _, _, _, err := resolveFileEndpointWithIdentity(context.Background(), open, primary, dedicatedClient, dedicated)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !dedicated.closed {
		t.Fatal("expected dedicated transport to be closed on cancellation")
	}
	if primaryCalls != 1 {
		t.Fatalf("expected single primary attempt, got %d", primaryCalls)
	}
}

// lateRemote reports that it was closed.
type lateRemote struct {
	fakeEndpointRemote
	closed chan struct{}
}

func (r *lateRemote) Close() error {
	close(r.closed)
	return nil
}

func TestResolveFileEndpointClosesALatePrimary(t *testing.T) {
	primary, dedicatedClient := &ssh.Client{}, &ssh.Client{}
	asked, answer := make(chan struct{}), make(chan struct{})
	late := &lateRemote{closed: make(chan struct{})}
	open := func(context.Context, *ssh.Client) (sftpclient.Remote, error) {
		close(asked)
		<-answer
		return late, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-asked
		cancel()
	}()
	if _, _, _, _, _, _, err := resolveFileEndpointWithIdentity(ctx, open, primary, dedicatedClient, &fakeEndpointRemote{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	close(answer)
	select {
	case <-late.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the primary subsystem that opened after the caller had left was never closed")
	}
}

func TestReadRemoteHostIdentityWithinTimesOut(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	stalled := &fakeEndpointRemote{
		cwd: "/home/user",
		openFn: func(string) (io.ReadCloser, error) {
			<-release
			return nil, os.ErrNotExist
		},
	}
	start := time.Now()
	id, ok := readRemoteHostIdentityWithin(context.Background(), stalled, 40*time.Millisecond)
	elapsed := time.Since(start)
	if ok || id != "" {
		t.Fatalf("expected empty unknown identity on timeout, got id=%q ok=%v", id, ok)
	}
	if elapsed > time.Second {
		t.Fatalf("expected timeout well under 1s, took %v", elapsed)
	}
}

func TestRemotesShareEndpointIdentityWithinTimesOut(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	stalled := &fakeEndpointRemote{
		cwd: "/home/user",
		openFn: func(string) (io.ReadCloser, error) {
			<-release
			return nil, os.ErrNotExist
		},
	}
	healthy := &fakeEndpointRemote{cwd: "/home/user"}
	start := time.Now()
	same, idA, idB := remotesShareEndpointIdentityWithin(context.Background(), stalled, healthy, 40*time.Millisecond)
	elapsed := time.Since(start)
	if same || idA != "" || idB != "" {
		t.Fatalf("expected same=false with empty IDs on incomplete comparison, got same=%v idA=%q idB=%q", same, idA, idB)
	}
	if elapsed > time.Second {
		t.Fatalf("expected timeout well under 1s, took %v", elapsed)
	}
}

func TestResolveFileEndpointCallerCanceledDuringComparison(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	primary := &ssh.Client{}
	dedicatedClient := &ssh.Client{}
	release := make(chan struct{})
	defer close(release)
	probe := &fakeEndpointRemote{
		cwd: "/home/user",
		openFn: func(string) (io.ReadCloser, error) {
			cancel()
			<-release
			return nil, os.ErrNotExist
		},
	}
	dedicated := &fakeEndpointRemote{
		cwd: "/home/user",
		openFn: func(string) (io.ReadCloser, error) {
			<-release
			return nil, os.ErrNotExist
		},
	}
	open := func(_ context.Context, c *ssh.Client) (sftpclient.Remote, error) {
		if c == primary {
			return probe, nil
		}
		return dedicated, nil
	}
	_, _, _, _, _, _, err := resolveFileEndpointWithIdentity(ctx, open, primary, dedicatedClient, dedicated)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !probe.closed || !dedicated.closed {
		t.Fatalf("expected both probe and dedicated closed on caller cancel, got probe=%v dedicated=%v", probe.closed, dedicated.closed)
	}
}

func TestRemotesShareEndpointIdentityWithinDedicatedStallPrefersPrimary(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	healthyPrimary := &fakeEndpointRemote{
		cwd: "/home/user",
		files: map[string]string{
			"/proc/sys/kernel/random/boot_id": "boot-p",
			"/etc/machine-id":                 "machine-p",
		},
	}
	stalledDedicated := &fakeEndpointRemote{
		cwd: "/home/user",
		openFn: func(string) (io.ReadCloser, error) {
			<-release
			return nil, os.ErrNotExist
		},
	}
	start := time.Now()
	same, idA, idB := remotesShareEndpointIdentityWithin(context.Background(), healthyPrimary, stalledDedicated, 40*time.Millisecond)
	elapsed := time.Since(start)
	if same || idA == "" || idB != "" {
		t.Fatalf("expected same=false with primary id when dedicated stalls, got same=%v idA=%q idB=%q", same, idA, idB)
	}
	if elapsed > time.Second {
		t.Fatalf("expected timeout well under 1s, took %v", elapsed)
	}
}

func TestReadRemoteHostIdentityWithinResetsStallOnProgress(t *testing.T) {
	const step = 25 * time.Millisecond
	files := map[string]string{
		"/proc/sys/kernel/random/boot_id": "boot-slow\n",
		"/etc/machine-id":                 "machine-slow\n",
	}
	stalled := &fakeEndpointRemote{
		cwd: "/home/user",
		openFn: func(path string) (io.ReadCloser, error) {
			time.Sleep(step)
			body, ok := files[path]
			if !ok {
				return nil, os.ErrNotExist
			}
			return &slowIdentityFile{data: []byte(body), delay: step}, nil
		},
	}
	id, ok := readRemoteHostIdentityWithin(context.Background(), stalled, 65*time.Millisecond)
	if !ok || id == "" {
		t.Fatalf("expected identity from a slow link that keeps answering, got id=%q ok=%v", id, ok)
	}
}

// TestReadRemoteHostIdentityProbesOneFileAtATime pins the identity probe to one
// outstanding SFTP request: some bastion SFTP proxies stop answering when a
// client opens several identity files at once, which leaves the file panel at
// "Loading remote files" forever (#4098).
func TestReadRemoteHostIdentityProbesOneFileAtATime(t *testing.T) {
	files := map[string]string{
		"/proc/sys/kernel/random/boot_id": "boot-serial\n",
		"/etc/machine-id":                 "machine-serial\n",
	}
	var active, maxActive atomic.Int32
	remote := &fakeEndpointRemote{
		cwd: "/home/user",
		openFn: func(path string) (io.ReadCloser, error) {
			n := active.Add(1)
			defer active.Add(-1)
			for {
				seen := maxActive.Load()
				if n <= seen || maxActive.CompareAndSwap(seen, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			body, ok := files[path]
			if !ok {
				return nil, os.ErrNotExist
			}
			return io.NopCloser(strings.NewReader(body)), nil
		},
	}
	id, ok := readRemoteHostIdentityWithin(context.Background(), remote, time.Second)
	if !ok || id == "" {
		t.Fatalf("expected identity from serial probe, got id=%q ok=%v", id, ok)
	}
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("identity probe kept %d SFTP requests in flight, want 1", got)
	}
}

type slowIdentityFile struct {
	data  []byte
	delay time.Duration
	sent  bool
}

func (f *slowIdentityFile) Read(p []byte) (int, error) {
	time.Sleep(f.delay)
	if f.sent {
		return 0, io.EOF
	}
	f.sent = true
	n := copy(p, f.data)
	if n == len(f.data) {
		return n, io.EOF
	}
	return n, nil
}

func (f *slowIdentityFile) Close() error {
	time.Sleep(f.delay)
	return nil
}
