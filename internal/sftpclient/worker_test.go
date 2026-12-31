package sftpclient

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeInfo struct {
	name string
	size int64
	mode os.FileMode
}

func (info fakeInfo) Name() string       { return info.name }
func (info fakeInfo) Size() int64        { return info.size }
func (info fakeInfo) Mode() os.FileMode  { return info.mode }
func (info fakeInfo) ModTime() time.Time { return time.Unix(1_700_000_000, 0) }
func (info fakeInfo) IsDir() bool        { return info.mode.IsDir() }
func (info fakeInfo) Sys() any           { return nil }

type fakeRemote struct {
	cwd     string
	infos   []os.FileInfo
	files   map[string][]byte
	chunk   int
	listErr error
	closed  chan struct{}
	opened  chan struct{}
	block   bool
	once    sync.Once
}

func (remote *fakeRemote) Getwd() (string, error) { return remote.cwd, nil }
func (remote *fakeRemote) ReadDir(string) ([]os.FileInfo, error) {
	return remote.infos, remote.listErr
}
func (remote *fakeRemote) Open(path string) (io.ReadCloser, error) {
	content, ok := remote.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	if remote.block {
		close(remote.opened)
		return blockingReadCloser{closed: remote.closed}, nil
	}
	return io.NopCloser(&chunkReader{content: content, chunk: remote.chunk}), nil
}
func (remote *fakeRemote) Close() error {
	remote.once.Do(func() { close(remote.closed) })
	return nil
}

type chunkReader struct {
	content []byte
	chunk   int
}

type blockingReadCloser struct {
	closed <-chan struct{}
}

func (reader blockingReadCloser) Read([]byte) (int, error) {
	<-reader.closed
	return 0, os.ErrClosed
}

func (blockingReadCloser) Close() error { return nil }

func (reader *chunkReader) Read(destination []byte) (int, error) {
	if len(reader.content) == 0 {
		return 0, io.EOF
	}
	count := min(len(destination), len(reader.content))
	if reader.chunk > 0 {
		count = min(count, reader.chunk)
	}
	copy(destination, reader.content[:count])
	reader.content = reader.content[count:]
	return count, nil
}

func waitResult(t *testing.T, worker *Worker) Result {
	t.Helper()
	select {
	case result := <-worker.Results():
		return result
	case <-time.After(time.Second):
		t.Fatal("worker did not complete")
		return Result{}
	}
}

func TestWorkerListsWorkingDirectoryWithDirectoriesFirst(t *testing.T) {
	remote := &fakeRemote{cwd: "/home/test", closed: make(chan struct{}), infos: []os.FileInfo{
		fakeInfo{name: "z.txt", size: 9},
		fakeInfo{name: "src", mode: os.ModeDir | 0o755},
		fakeInfo{name: "A.txt", size: 3},
	}}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	if !worker.List("") {
		t.Fatal("list was not queued")
	}
	result := waitResult(t, worker)
	if result.Err != nil || result.Path != "/home/test" {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"src", "A.txt", "z.txt"}
	for index, entry := range result.Entries {
		if entry.Name != want[index] {
			t.Fatalf("entries = %+v", result.Entries)
		}
	}
}

func TestWorkerDownloadsEveryChunkBoundary(t *testing.T) {
	content := []byte("alpha\x00beta\ngamma")
	for _, chunk := range []int{1, 2, 3, 7, len(content)} {
		t.Run(string(rune('a'+chunk)), func(t *testing.T) {
			remote := &fakeRemote{closed: make(chan struct{}), files: map[string][]byte{"/remote/data.bin": content}, chunk: chunk}
			worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
			defer worker.Close()
			target := filepath.Join(t.TempDir(), "data.bin")
			if !worker.Download("/remote/data.bin", target) {
				t.Fatal("download was not queued")
			}
			result := waitResult(t, worker)
			if result.Err != nil || result.Bytes != int64(len(content)) {
				t.Fatalf("result = %+v", result)
			}
			got, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(got, content) {
				t.Fatalf("download = %q, %v", got, err)
			}
		})
	}
}

func TestWorkerReportsOpenAndListErrors(t *testing.T) {
	want := errors.New("subsystem unavailable")
	worker := NewWorker(func() (Remote, error) { return nil, want }, nil)
	defer worker.Close()
	worker.List("/")
	if result := waitResult(t, worker); !errors.Is(result.Err, want) {
		t.Fatalf("open error = %v", result.Err)
	}

	remote := &fakeRemote{closed: make(chan struct{}), listErr: os.ErrPermission}
	worker.Close()
	<-worker.Done()
	worker = NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	worker.List("/root")
	if result := waitResult(t, worker); !errors.Is(result.Err, os.ErrPermission) {
		t.Fatalf("list error = %v", result.Err)
	}
}

func TestWorkerCancelInterruptsDownloadAndRemovesPartialFile(t *testing.T) {
	remote := &fakeRemote{
		closed: make(chan struct{}), opened: make(chan struct{}), block: true,
		files: map[string][]byte{"/remote/blocked.bin": []byte("unused")},
	}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	target := filepath.Join(t.TempDir(), "blocked.bin")
	if !worker.Download("/remote/blocked.bin", target) {
		t.Fatal("download was not queued")
	}
	select {
	case <-remote.opened:
	case <-time.After(time.Second):
		t.Fatal("download did not start")
	}
	worker.Cancel()
	if result := waitResult(t, worker); !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("cancel result = %+v", result)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial target remains: %v", err)
	}
}

// treeRemote answers for a fixed tree, so a walk can be followed without a
// network: the folders listed and the paths removed come back in order.
type treeRemote struct {
	*fakeRemote
	mu         sync.Mutex // removals are pipelined, so the fake is called concurrently
	dirs       map[string][]os.FileInfo
	links      map[string]string
	failRemove map[string]error
	listed     []string
	removed    []string
}

func (remote *treeRemote) ReadDir(directory string) ([]os.FileInfo, error) {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	remote.listed = append(remote.listed, directory)
	entries, ok := remote.dirs[directory]
	if !ok {
		return nil, os.ErrNotExist
	}
	return entries, nil
}

func (remote *treeRemote) Lstat(name string) (os.FileInfo, error) {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if _, ok := remote.links[name]; ok {
		return fakeInfo{name: path.Base(name), mode: os.ModeSymlink | 0o777}, nil
	}
	if _, ok := remote.dirs[name]; ok {
		return fakeInfo{name: path.Base(name), mode: os.ModeDir | 0o755}, nil
	}
	for _, entry := range remote.dirs[path.Dir(name)] {
		if entry.Name() == path.Base(name) {
			return entry, nil
		}
	}
	return nil, os.ErrNotExist
}

func (remote *treeRemote) Remove(name string) error {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if err := remote.failRemove[name]; err != nil {
		return err
	}
	remote.removed = append(remote.removed, name)
	return nil
}

func (remote *treeRemote) RemoveDirectory(name string) error {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if err := remote.failRemove[name]; err != nil {
		return err
	}
	delete(remote.dirs, name)
	remote.removed = append(remote.removed, name)
	return nil
}

func newTreeRemote(dirs map[string][]os.FileInfo, links map[string]string) *treeRemote {
	return &treeRemote{fakeRemote: &fakeRemote{closed: make(chan struct{})}, dirs: dirs, links: links}
}

func TestWorkerEmptiesAFolderFromTheBottomUpWithoutFollowingLinks(t *testing.T) {
	remote := newTreeRemote(map[string][]os.FileInfo{
		"/data": {
			fakeInfo{name: "a.txt", size: 1},
			fakeInfo{name: "sub", mode: os.ModeDir | 0o755},
			fakeInfo{name: "outside", mode: os.ModeSymlink | 0o777},
		},
		"/data/sub":  {fakeInfo{name: "b.txt", size: 1}},
		"/elsewhere": {fakeInfo{name: "kept.txt", size: 1}},
	}, map[string]string{"/data/outside": "/elsewhere"})
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveDirectory("/data") {
		t.Fatal("the removal was not queued")
	}
	if result := waitResult(t, worker); result.Err != nil {
		t.Fatalf("remove directory result = %+v", result)
	}
	if slices.Contains(remote.listed, "/elsewhere") {
		t.Fatal("the link was followed: the folder it points at was emptied")
	}
	// Removals are pipelined, so only the order that matters is fixed: a folder
	// goes after everything inside it.
	want := []string{"/data/a.txt", "/data/sub/b.txt", "/data/sub", "/data/outside", "/data"}
	if len(remote.removed) != len(want) {
		t.Fatalf("removed %q, want the same entries as %q", remote.removed, want)
	}
	for _, entry := range want {
		if !slices.Contains(remote.removed, entry) {
			t.Fatalf("removed %q, missing %q", remote.removed, entry)
		}
	}
	for _, folder := range []string{"/data/sub", "/data"} {
		position := slices.Index(remote.removed, folder)
		for _, inside := range remote.removed[position+1:] {
			if strings.HasPrefix(inside, folder+"/") {
				t.Fatalf("%s was removed before %s inside it: %q", folder, inside, remote.removed)
			}
		}
	}
	if len(remote.dirs["/elsewhere"]) != 1 {
		t.Fatalf("what the link points at = %+v", remote.dirs["/elsewhere"])
	}
}

func TestWorkerRemovesALinkToAFolderAsTheLinkItIs(t *testing.T) {
	remote := newTreeRemote(map[string][]os.FileInfo{
		"/data":     {fakeInfo{name: "link", mode: os.ModeSymlink | 0o777}},
		"/data/sub": {fakeInfo{name: "kept.txt", size: 1}},
	}, map[string]string{"/data/link": "/data/sub"})
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveDirectory("/data/link") {
		t.Fatal("the removal was not queued")
	}
	if result := waitResult(t, worker); result.Err != nil {
		t.Fatalf("remove link result = %+v", result)
	}
	if len(remote.listed) != 0 {
		t.Fatalf("the link was listed through: %q", remote.listed)
	}
	if !slices.Equal(remote.removed, []string{"/data/link"}) {
		t.Fatalf("removed %q, want only the link", remote.removed)
	}
	if len(remote.dirs["/data/sub"]) != 1 {
		t.Fatalf("the folder the link points at = %+v", remote.dirs["/data/sub"])
	}
}

// A forced removal is rm -rf's useful half: one refused entry does not stop the
// rest of the tree, and the result says what was left behind.
func TestWorkerForceRemovalKeepsGoingAfterAFailure(t *testing.T) {
	remote := newTreeRemote(map[string][]os.FileInfo{
		"/data": {
			fakeInfo{name: "blocked.txt", size: 1},
			fakeInfo{name: "later.txt", size: 1},
		},
		"/data/sub": {fakeInfo{name: "inner.txt", size: 1}},
	}, nil)
	remote.dirs["/data"] = append(remote.dirs["/data"], fakeInfo{name: "sub", mode: os.ModeDir | 0o755})
	remote.failRemove = map[string]error{"/data/blocked.txt": os.ErrPermission}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveDirectoryForce("/data") {
		t.Fatal("the forced removal was not queued")
	}
	result := waitResult(t, worker)
	var partial *PartialRemoveError
	if !errors.As(result.Err, &partial) || partial.Failed != 1 {
		t.Fatalf("forced removal result = %+v", result)
	}
	if result.Removed != 4 || result.Failures != 1 {
		t.Fatalf("removed=%d failures=%d, want 4/1", result.Removed, result.Failures)
	}
	if slices.Contains(remote.removed, "/data/blocked.txt") {
		t.Fatal("the refused file was reported as removed")
	}
	for _, want := range []string{"/data/later.txt", "/data/sub/inner.txt", "/data/sub", "/data"} {
		if !slices.Contains(remote.removed, want) {
			t.Fatalf("forced removal did not reach %q: %q", want, remote.removed)
		}
	}
}

func TestWorkerNormalRemovalStopsAtTheFirstFailure(t *testing.T) {
	// A request already in flight can finish after a failure. Make every
	// request in the first batch fail so later.txt cannot be in that batch.
	entries := make([]os.FileInfo, 0, removeInFlight+1)
	blocked := make(map[string]error, removeInFlight)
	for i := range removeInFlight {
		name := fmt.Sprintf("blocked-%d.txt", i)
		entries = append(entries, fakeInfo{name: name, size: 1})
		blocked["/data/"+name] = os.ErrPermission
	}
	entries = append(entries, fakeInfo{name: "later.txt", size: 1})
	remote := newTreeRemote(map[string][]os.FileInfo{"/data": entries}, nil)
	remote.failRemove = blocked
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveDirectory("/data") {
		t.Fatal("the normal removal was not queued")
	}
	if result := waitResult(t, worker); !errors.Is(result.Err, os.ErrPermission) {
		t.Fatalf("normal removal result = %+v", result)
	}
	if slices.Contains(remote.removed, "/data/later.txt") {
		t.Fatal("a normal removal kept going after the first failure")
	}
}

func TestWorkerForceRemovalTreatsAMissingPathAsRemoved(t *testing.T) {
	remote := newTreeRemote(map[string][]os.FileInfo{}, nil)
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveFileForce("/data/gone.txt") {
		t.Fatal("the forced file removal was not queued")
	}
	result := waitResult(t, worker)
	if result.Err != nil || result.Removed != 1 {
		t.Fatalf("forced missing file result = %+v", result)
	}

	if !worker.RemoveDirectoryForce("/data/gone-dir") {
		t.Fatal("the forced folder removal was not queued")
	}
	result = waitResult(t, worker)
	if result.Err != nil || result.Removed != 1 {
		t.Fatalf("forced missing folder result = %+v", result)
	}
}

// endlessRemote lists one more folder inside every folder it is asked about, as
// a looping mount or a hostile server would.
type endlessRemote struct{ *treeRemote }

func (remote endlessRemote) ReadDir(directory string) ([]os.FileInfo, error) {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	remote.listed = append(remote.listed, directory)
	return []os.FileInfo{fakeInfo{name: "again", mode: os.ModeDir | 0o755}}, nil
}

func TestWorkerGivesUpOnATreeThatNeverEnds(t *testing.T) {
	remote := endlessRemote{newTreeRemote(map[string][]os.FileInfo{"/loop": nil}, nil)}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveDirectory("/loop") {
		t.Fatal("the removal was not queued")
	}
	if result := waitResult(t, worker); result.Err == nil {
		t.Fatal("an endless tree was walked to its end")
	}
	if len(remote.listed) > maxRemoveDepth+2 {
		t.Fatalf("listed %d folders before giving up", len(remote.listed))
	}
	if len(remote.removed) != 0 {
		t.Fatalf("removed %q from a tree that was never finished", remote.removed)
	}
}

func TestWorkerRefusesToRemoveThroughAnEntryNamedLikeAPath(t *testing.T) {
	remote := newTreeRemote(map[string][]os.FileInfo{
		"/data": {fakeInfo{name: "../other", size: 1}},
	}, nil)
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveDirectory("/data") {
		t.Fatal("the removal was not queued")
	}
	if result := waitResult(t, worker); !errors.Is(result.Err, ErrPathTraversal) {
		t.Fatalf("remove directory error = %v, want path traversal", result.Err)
	}
	if len(remote.removed) != 0 {
		t.Fatalf("removed %q", remote.removed)
	}
}

func BenchmarkEntriesFrom(b *testing.B) {
	infos := make([]os.FileInfo, 128)
	for index := range infos {
		mode := os.FileMode(0o644)
		if index%8 == 0 {
			mode = os.ModeDir | 0o755
		}
		infos[index] = fakeInfo{name: "entry-" + string(rune(index+32)), size: int64(index), mode: mode}
	}
	b.ReportAllocs()
	for b.Loop() {
		if entries := entriesFrom(infos); len(entries) != len(infos) {
			b.Fatal(len(entries))
		}
	}
}

// linkRemote can follow links, and counts the round trips a listing spends on
// them. Path completion must not pay for a followed link per entry.
type linkRemote struct {
	fakeRemote
	lookups int
}

func (remote *linkRemote) ReadLink(string) (string, error) {
	remote.lookups++
	return "/target", nil
}

func (remote *linkRemote) Stat(string) (os.FileInfo, error) {
	remote.lookups++
	return fakeInfo{name: "target", mode: os.ModeDir}, nil
}

func (remote *linkRemote) Symlink(string, string) error { return nil }

func TestWorkerListNamesSkipsOwnerAndLinkWork(t *testing.T) {
	remote := &linkRemote{fakeRemote: fakeRemote{cwd: "/home/test", closed: make(chan struct{}), infos: []os.FileInfo{
		fakeInfo{name: "z.txt", size: 9},
		fakeInfo{name: "src", mode: os.ModeDir | 0o755},
		fakeInfo{name: "link", mode: os.ModeSymlink | 0o777},
	}}}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	if !worker.ListNames("/home/test") {
		t.Fatal("names listing was not queued")
	}
	result := waitResult(t, worker)
	if result.Err != nil || !result.NamesOnly || result.Path != "/home/test" {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"src", "link", "z.txt"}
	if len(result.Entries) != len(want) {
		t.Fatalf("entries = %+v", result.Entries)
	}
	for index, entry := range result.Entries {
		if entry.Name != want[index] || entry.HasOwner || entry.LinkDir {
			t.Fatalf("entry %d = %+v, want %q without owner or link work", index, entry, want[index])
		}
	}
	if remote.lookups != 0 {
		t.Fatalf("the names listing followed %d links", remote.lookups)
	}
}

// A backend that streams through a bounded transport caps the worker's handle
// budget, so its opens queue at the budget instead of blocking inside it.
func TestHandleBudgetCapsAtBackendCapacity(t *testing.T) {
	budget := newHandleBudget(defaultInitialOpenHandles, defaultMaxOpenHandles)
	budget.capAt(ContainerStreams)
	budget.mu.Lock()
	limit, maxLimit := budget.limit, budget.maxLimit
	budget.mu.Unlock()
	if limit != ContainerStreams || maxLimit != ContainerStreams {
		t.Fatalf("budget = %d/%d, want %d", limit, maxLimit, ContainerStreams)
	}
	// A backend that states no capacity leaves the budget as it was.
	budget.capAt(0)
	if got := budget.currentLimit(); got != ContainerStreams {
		t.Fatalf("budget after an empty capacity = %d", got)
	}
}

// pipelinedRemote holds every file removal until several are in flight at once,
// which a removal that sends one request and waits for its answer never reaches.
type pipelinedRemote struct {
	*treeRemote
	arrived chan struct{}
	release chan struct{}
}

func (remote *pipelinedRemote) Remove(name string) error {
	remote.arrived <- struct{}{}
	select {
	case <-remote.release:
	case <-time.After(5 * time.Second):
		return errors.New("removals were sent one at a time")
	}
	return remote.treeRemote.Remove(name)
}

func TestWorkerRemovalKeepsSeveralRequestsInFlight(t *testing.T) {
	const files = 8
	entries := make([]os.FileInfo, 0, files)
	for index := range files {
		entries = append(entries, fakeInfo{name: fmt.Sprintf("f%d.js", index), size: 1})
	}
	remote := &pipelinedRemote{
		treeRemote: newTreeRemote(map[string][]os.FileInfo{"/data": entries}, nil),
		arrived:    make(chan struct{}, files),
		release:    make(chan struct{}),
	}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveDirectory("/data") {
		t.Fatal("the removal was not queued")
	}
	for range files {
		select {
		case <-remote.arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("the removal did not send its requests ahead of the answers")
		}
	}
	close(remote.release)
	if result := waitResult(t, worker); result.Err != nil || result.Removed != files+1 {
		t.Fatalf("remove directory result = %+v", result)
	}
}

func TestWorkerDropIdleClient(t *testing.T) {
	var opens atomic.Int32
	worker := NewWorker(func() (Remote, error) {
		opens.Add(1)
		return newTreeRemote(map[string][]os.FileInfo{
			"/": {fakeInfo{name: "note.txt", size: 4}},
		}, nil), nil
	}, nil)
	defer worker.Close()

	if !worker.List("/") {
		t.Fatal("first List failed")
	}
	if res := waitResult(t, worker); res.Err != nil {
		t.Fatalf("first List err: %v", res.Err)
	}
	if !worker.List("/") {
		t.Fatal("second List failed")
	}
	if res := waitResult(t, worker); res.Err != nil {
		t.Fatalf("second List err: %v", res.Err)
	}
	if got := opens.Load(); got != 1 {
		t.Fatalf("opens before DropIdleClient = %d, want 1", got)
	}

	if !worker.DropIdleClient() {
		t.Fatal("DropIdleClient = false on idle worker")
	}
	if !worker.List("/") {
		t.Fatal("third List failed")
	}
	if res := waitResult(t, worker); res.Err != nil {
		t.Fatalf("third List err: %v", res.Err)
	}
	if got := opens.Load(); got != 2 {
		t.Fatalf("opens after DropIdleClient = %d, want 2", got)
	}
}
