package sftpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncMemNode is one file or directory in an in-memory SFTP server used to
// test server-to-server directory comparison and sync without touching disk.
type syncMemNode struct {
	name       string
	isDir      bool
	isLink     bool
	linkTarget string
	mode       os.FileMode
	modTime    time.Time
	data       []byte
}

type syncMemInfo struct {
	node syncMemNode
}

func (i syncMemInfo) Name() string       { return i.node.name }
func (i syncMemInfo) Size() int64        { return int64(len(i.node.data)) }
func (i syncMemInfo) Mode() os.FileMode  { return i.node.mode }
func (i syncMemInfo) ModTime() time.Time { return i.node.modTime }
func (i syncMemInfo) IsDir() bool        { return i.node.isDir }
func (i syncMemInfo) Sys() any           { return nil }

type syncMemFS struct {
	mu           sync.Mutex
	nodes        map[string]*syncMemNode
	readDirCalls []string
	failReadDir  map[string]error
	failMkdir    map[string]error
	failOpen     map[string]error
	failWrite    map[string]error
	failRemove   map[string]error
	failStageMk  error
	failStagePub error
	onStageClose func(stagePath string)
	noPosix      bool
	noRealPath   bool
	noEndpointID bool
}

func newSyncMemFS() *syncMemFS {
	return &syncMemFS{
		nodes: map[string]*syncMemNode{
			"/": {name: "/", isDir: true, mode: os.ModeDir | 0o755, modTime: time.Unix(1700000000, 0)},
		},
		failReadDir: map[string]error{},
		failMkdir:   map[string]error{},
		failOpen:    map[string]error{},
		failWrite:   map[string]error{},
		failRemove:  map[string]error{},
	}
}

func (fs *syncMemFS) addDir(p string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	p = path.Clean(p)
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	cur := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		cur += "/" + part
		if _, ok := fs.nodes[cur]; !ok {
			fs.nodes[cur] = &syncMemNode{name: part, isDir: true, mode: os.ModeDir | 0o755, modTime: time.Unix(1700000000, 0)}
		}
	}
}

func (fs *syncMemFS) addFile(p string, data string, modTime time.Time) {
	fs.addDir(path.Dir(p))
	fs.mu.Lock()
	defer fs.mu.Unlock()
	p = path.Clean(p)
	fs.nodes[p] = &syncMemNode{
		name:    path.Base(p),
		mode:    0o644,
		modTime: modTime,
		data:    []byte(data),
	}
}

func (fs *syncMemFS) addSymlink(p string) {
	fs.addSymlinkTo(p, "")
}

func (fs *syncMemFS) addSymlinkTo(p, target string) {
	fs.addDir(path.Dir(p))
	fs.mu.Lock()
	defer fs.mu.Unlock()
	p = path.Clean(p)
	fs.nodes[p] = &syncMemNode{
		name:       path.Base(p),
		isLink:     true,
		linkTarget: target,
		mode:       os.ModeSymlink | 0o777,
		modTime:    time.Unix(1700000000, 0),
	}
}

func (fs *syncMemFS) open() (Remote, error) {
	return &syncMemRemote{fs: fs}, nil
}

type syncMemRemote struct {
	fs *syncMemFS
}

func (r *syncMemRemote) Getwd() (string, error) { return "/", nil }
func (r *syncMemRemote) Close() error           { return nil }

func (r *syncMemRemote) EndpointIdentity() string {
	if r.fs.noEndpointID {
		return ""
	}
	return fmt.Sprintf("memfs:%p", r.fs)
}

func (r *syncMemRemote) RealPath(p string) (string, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	if r.fs.noRealPath {
		return "", errors.New("realpath unsupported")
	}
	return r.resolvePathLocked(p, 0)
}

func (r *syncMemRemote) resolvePathLocked(p string, depth int) (string, error) {
	if depth > 16 {
		return "", errors.New("too many levels of symbolic links")
	}
	p = path.Clean(p)
	if p == "/" {
		return "/", nil
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	cur := "/"
	for i, part := range parts {
		if part == "" {
			continue
		}
		next := path.Join(cur, part)
		node, ok := r.fs.nodes[next]
		if !ok {
			return "", os.ErrNotExist
		}
		if node.isLink && node.linkTarget != "" {
			target := node.linkTarget
			if !path.IsAbs(target) {
				target = path.Join(cur, target)
			}
			rest := strings.Join(parts[i+1:], "/")
			if rest != "" {
				target = path.Join(target, rest)
			}
			return r.resolvePathLocked(target, depth+1)
		}
		cur = next
	}
	return cur, nil
}

func (r *syncMemRemote) HasExtension(name string) (string, bool) {
	if name == posixRenameExtension && !r.fs.noPosix {
		return "1", true
	}
	return "", false
}

func (r *syncMemRemote) ReadDir(dir string) ([]os.FileInfo, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	dir = path.Clean(dir)
	r.fs.readDirCalls = append(r.fs.readDirCalls, dir)
	if err := r.fs.failReadDir[dir]; err != nil {
		return nil, err
	}
	node, ok := r.fs.nodes[dir]
	if !ok {
		return nil, os.ErrNotExist
	}
	if !node.isDir {
		return nil, errors.New("not a directory")
	}
	var out []os.FileInfo
	for p, child := range r.fs.nodes {
		if p == "/" || path.Dir(p) != dir {
			continue
		}
		out = append(out, syncMemInfo{node: *child})
	}
	return out, nil
}

func (r *syncMemRemote) Open(p string) (io.ReadCloser, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if err := r.fs.failOpen[p]; err != nil {
		return nil, err
	}
	node, ok := r.fs.nodes[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(slices.Clone(node.data))), nil
}

func (r *syncMemRemote) Lstat(p string) (os.FileInfo, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	node, ok := r.fs.nodes[path.Clean(p)]
	if !ok {
		return nil, os.ErrNotExist
	}
	return syncMemInfo{node: *node}, nil
}

func (r *syncMemRemote) Mkdir(p string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if err := r.fs.failMkdir[p]; err != nil {
		return err
	}
	if r.fs.failStageMk != nil && strings.Contains(path.Base(p), ".part") {
		return r.fs.failStageMk
	}
	if _, ok := r.fs.nodes[p]; ok {
		return os.ErrExist
	}
	if _, ok := r.fs.nodes[path.Dir(p)]; !ok {
		return os.ErrNotExist
	}
	r.fs.nodes[p] = &syncMemNode{name: path.Base(p), isDir: true, mode: os.ModeDir | 0o755, modTime: time.Now()}
	return nil
}

func (r *syncMemRemote) Chmod(p string, mode os.FileMode) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	node, ok := r.fs.nodes[path.Clean(p)]
	if !ok {
		return os.ErrNotExist
	}
	node.mode = (node.mode &^ os.ModePerm) | mode.Perm()
	return nil
}

func (r *syncMemRemote) Chtimes(p string, _, mtime time.Time) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	node, ok := r.fs.nodes[path.Clean(p)]
	if !ok {
		return os.ErrNotExist
	}
	node.modTime = mtime
	return nil
}

func (r *syncMemRemote) moveSubtreeLocked(oldPath, newPath string) {
	node := r.fs.nodes[oldPath]
	delete(r.fs.nodes, oldPath)
	node.name = path.Base(newPath)
	r.fs.nodes[newPath] = node
	if !node.isDir {
		return
	}
	prefix := oldPath + "/"
	var childKeys []string
	for p := range r.fs.nodes {
		if strings.HasPrefix(p, prefix) {
			childKeys = append(childKeys, p)
		}
	}
	for _, oldChild := range childKeys {
		child := r.fs.nodes[oldChild]
		delete(r.fs.nodes, oldChild)
		newChild := newPath + "/" + strings.TrimPrefix(oldChild, prefix)
		r.fs.nodes[newChild] = child
	}
}

func (r *syncMemRemote) Rename(oldPath, newPath string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	oldPath, newPath = path.Clean(oldPath), path.Clean(newPath)
	if r.fs.failStagePub != nil && strings.Contains(path.Base(oldPath), ".part") {
		return r.fs.failStagePub
	}
	if err := r.fs.failWrite[newPath]; err != nil {
		return err
	}
	if _, exists := r.fs.nodes[newPath]; exists {
		return os.ErrExist
	}
	if _, ok := r.fs.nodes[oldPath]; !ok {
		return os.ErrNotExist
	}
	r.moveSubtreeLocked(oldPath, newPath)
	return nil
}

func (r *syncMemRemote) PosixRename(oldPath, newPath string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	oldPath, newPath = path.Clean(oldPath), path.Clean(newPath)
	if r.fs.failStagePub != nil && strings.Contains(path.Base(oldPath), ".part") {
		return r.fs.failStagePub
	}
	if err := r.fs.failWrite[newPath]; err != nil {
		return err
	}
	if _, ok := r.fs.nodes[oldPath]; !ok {
		return os.ErrNotExist
	}
	r.moveSubtreeLocked(oldPath, newPath)
	return nil
}

func (r *syncMemRemote) Remove(p string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if err := r.fs.failRemove[p]; err != nil {
		return err
	}
	node, ok := r.fs.nodes[p]
	if !ok {
		return os.ErrNotExist
	}
	if node.isDir {
		return errors.New("is a directory")
	}
	delete(r.fs.nodes, p)
	return nil
}

func (r *syncMemRemote) RemoveDirectory(p string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if err := r.fs.failRemove[p]; err != nil {
		return err
	}
	node, ok := r.fs.nodes[p]
	if !ok {
		return os.ErrNotExist
	}
	if !node.isDir {
		return errors.New("not a directory")
	}
	for other := range r.fs.nodes {
		if other != p && path.Dir(other) == p {
			return errors.New("directory not empty")
		}
	}
	delete(r.fs.nodes, p)
	return nil
}

type syncMemFile struct {
	fs   *syncMemFS
	path string
	buf  bytes.Buffer
	rd   *bytes.Reader
	wr   bool
}

func (f *syncMemFile) Read(p []byte) (int, error) {
	if f.rd == nil {
		return 0, io.EOF
	}
	return f.rd.Read(p)
}

func (f *syncMemFile) Write(p []byte) (int, error) {
	if !f.wr {
		return 0, errors.New("read-only")
	}
	return f.buf.Write(p)
}

func (f *syncMemFile) Seek(offset int64, whence int) (int64, error) {
	if f.rd != nil {
		return f.rd.Seek(offset, whence)
	}
	return int64(f.buf.Len()), nil
}

func (f *syncMemFile) Stat() (os.FileInfo, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	node, ok := f.fs.nodes[f.path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return syncMemInfo{node: *node}, nil
}

func (f *syncMemFile) Sync() error          { return nil }
func (f *syncMemFile) Truncate(int64) error { return nil }

func (f *syncMemFile) Close() error {
	if !f.wr {
		return nil
	}
	f.fs.mu.Lock()
	node, ok := f.fs.nodes[f.path]
	if ok {
		node.data = slices.Clone(f.buf.Bytes())
	}
	hook := f.fs.onStageClose
	f.fs.mu.Unlock()
	if hook != nil && strings.Contains(f.path, ".part") {
		hook(f.path)
	}
	return nil
}

func (r *syncMemRemote) OpenTransferFile(p string, flags int) (TransferFile, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if flags&(os.O_WRONLY|os.O_RDWR|os.O_CREATE) != 0 {
		if err := r.fs.failOpen[p]; err != nil {
			return nil, err
		}
		if err := r.fs.failOpen["*stage*"]; err != nil && strings.Contains(path.Base(p), ".part") {
			return nil, err
		}
		if _, ok := r.fs.nodes[path.Dir(p)]; !ok {
			return nil, os.ErrNotExist
		}
		if flags&os.O_EXCL != 0 {
			if _, exists := r.fs.nodes[p]; exists {
				return nil, os.ErrExist
			}
		}
		r.fs.nodes[p] = &syncMemNode{name: path.Base(p), mode: 0o644, modTime: time.Now()}
		return &syncMemFile{fs: r.fs, path: p, wr: true}, nil
	}
	if err := r.fs.failOpen[p]; err != nil {
		return nil, err
	}
	node, ok := r.fs.nodes[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &syncMemFile{fs: r.fs, path: p, rd: bytes.NewReader(slices.Clone(node.data))}, nil
}

func TestDirSyncExcludeMatcher(t *testing.T) {
	patterns := ParseExcludePatterns(".git, .svn; build/\n*.tmp\nsrc/out\n**/cache")
	matcher := NewExcludeMatcher(patterns)

	wantExcluded := []struct {
		rel   string
		isDir bool
	}{
		{".git", true},
		{".git/config", false},
		{"sub/.svn/entries", false},
		{"build", true},
		{"build/app.bin", false},
		{"deep/build/obj.o", false},
		{"notes.tmp", false},
		{"a/b/c.tmp", false},
		{"src/out", true},
		{"src/out/bundle.js", false},
		{"a/b/cache/data", false},
	}
	for _, tc := range wantExcluded {
		if !matcher.Match(tc.rel, tc.isDir) {
			t.Errorf("expected %q (dir=%v) to be excluded", tc.rel, tc.isDir)
		}
	}

	wantIncluded := []struct {
		rel   string
		isDir bool
	}{
		{"build", false}, // dir-only pattern "build/" should not exclude a plain file named "build"
		{"src/main.go", false},
		{"other/out/bundle.js", false},
		{".env", false},
	}
	for _, tc := range wantIncluded {
		if matcher.Match(tc.rel, tc.isDir) {
			t.Errorf("expected %q (dir=%v) NOT to be excluded", tc.rel, tc.isDir)
		}
	}
}

func TestDirSyncCompareAndPlanRemoteToRemote(t *testing.T) {
	t0 := time.Unix(1700000100, 0)
	tNewer := t0.Add(60 * time.Second)

	serverA := newSyncMemFS()
	serverA.addFile("/srv/app/same.txt", "identical", t0)
	serverA.addFile("/srv/app/new.txt", "only-on-a", t0)
	serverA.addFile("/srv/app/sub/changed.txt", "updated-content", tNewer)
	serverA.addFile("/srv/app/.git/HEAD", "ref: refs/heads/main", t0)
	serverA.addFile("/srv/app/build/output.bin", "1234", t0)
	serverA.addSymlink("/srv/app/link")

	serverB := newSyncMemFS()
	serverB.addFile("/srv/app/same.txt", "identical", t0.Add(time.Second)) // within 2s tolerance
	serverB.addFile("/srv/app/sub/changed.txt", "old", t0)
	serverB.addFile("/srv/app/extra.txt", "only-on-b", t0)
	serverB.addFile("/srv/app/.svn/entries", "svn", t0)

	sideA := SyncSide{Root: "/srv/app", OpenRemote: serverA.open}
	sideB := SyncSide{Root: "/srv/app", OpenRemote: serverB.open}

	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{
		Excludes: ParseExcludePatterns(".git, .svn, build/"),
	})
	if err != nil {
		t.Fatalf("CompareDirectories failed: %v", err)
	}
	if res.IdenticalFiles != 1 || res.IdenticalDirs != 1 {
		t.Fatalf("identical counts = (%d files, %d dirs), want (1, 1)", res.IdenticalFiles, res.IdenticalDirs)
	}
	if res.SkippedSymlinks != 1 {
		t.Fatalf("SkippedSymlinks = %d, want 1", res.SkippedSymlinks)
	}
	// Excluded folders must have been pruned without descending into them.
	for _, called := range serverA.readDirCalls {
		if strings.Contains(called, ".git") || strings.Contains(called, "build") {
			t.Errorf("walk descended into excluded folder %q", called)
		}
	}

	// Default A -> B plan with deleteExtra = false: extra.txt is shown as
	// DiffMissing with SyncActionNone and Selected = false.
	planAB := BuildSyncPlan(res, SyncAToB, false)
	byPath := map[string]SyncPlanItem{}
	for _, item := range planAB {
		byPath[item.RelPath] = item
	}
	if len(byPath) != 3 {
		t.Fatalf("planAB has %d items, want 3: %+v", len(byPath), planAB)
	}
	if got := byPath["new.txt"]; got.Status != DiffNew || got.Action != SyncActionCopy || !got.Selected {
		t.Errorf("new.txt = %+v, want DiffNew/Copy/Selected", got)
	}
	if got := byPath["sub/changed.txt"]; got.Status != DiffChanged || got.Action != SyncActionUpdate || !got.Selected {
		t.Errorf("sub/changed.txt = %+v, want DiffChanged/Update/Selected", got)
	}
	if got := byPath["extra.txt"]; got.Status != DiffMissing || got.Action != SyncActionNone || got.Selected {
		t.Errorf("extra.txt = %+v, want DiffMissing/None/Unselected", got)
	}

	// Flip direction to B -> A with deleteExtra = true without re-scanning.
	planBA := BuildSyncPlan(res, SyncBToA, true)
	byPathBA := map[string]SyncPlanItem{}
	for _, item := range planBA {
		byPathBA[item.RelPath] = item
	}
	if got := byPathBA["extra.txt"]; got.Status != DiffNew || got.Action != SyncActionCopy || !got.Selected {
		t.Errorf("B->A extra.txt = %+v, want DiffNew/Copy/Selected", got)
	}
	if got := byPathBA["new.txt"]; got.Status != DiffMissing || got.Action != SyncActionDelete || !got.Selected {
		t.Errorf("B->A new.txt = %+v, want DiffMissing/Delete/Selected", got)
	}
}

func TestDirSyncExecuteRelayedSelectiveDeleteAndRetry(t *testing.T) {
	t0 := time.Unix(1700001000, 0)
	tNew := t0.Add(120 * time.Second)

	serverA := newSyncMemFS()
	serverA.addFile("/a/nested/deep/file.txt", "hello-deep", tNew)
	serverA.addFile("/a/update.txt", "v2-bytes", tNew)
	serverA.addFile("/a/skip-me.txt", "not-selected", tNew)
	serverA.addFile("/a/flaky.txt", "retry-payload", tNew)

	serverB := newSyncMemFS()
	serverB.noPosix = true // exercise SFTP v3 fallback replace as well
	serverB.addFile("/b/update.txt", "v1", t0)
	serverB.addFile("/b/old-dir/remove.txt", "gone", t0)
	serverB.addFile("/b/old-dir/keep.txt", "stay", t0)
	serverB.failWrite["/b/flaky.txt"] = errors.New("temporary permission error")

	sideA := SyncSide{Root: "/a", OpenRemote: serverA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: serverB.open}

	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, true)
	for i := range plan {
		switch plan[i].RelPath {
		case "skip-me.txt", "old-dir/keep.txt":
			plan[i].Selected = false
		case "old-dir":
			// Keep old-dir selected to verify non-empty dir is NOT wiped while
			// keep.txt remains unchecked.
			plan[i].Selected = true
		}
	}

	events := map[string]SyncItemEvent{}
	summary := ExecuteSync(context.Background(), sideA, sideB, plan, func(ev SyncItemEvent) {
		events[ev.RelPath] = ev
	})
	if summary.Canceled {
		t.Fatal("unexpected cancel")
	}
	if events["flaky.txt"].State != SyncItemFailed {
		t.Fatalf("flaky.txt state = %v, want Failed", events["flaky.txt"].State)
	}
	if events["nested/deep/file.txt"].State != SyncItemDone {
		t.Fatalf("nested/deep/file.txt state = %v, want Done (err=%s)", events["nested/deep/file.txt"].State, events["nested/deep/file.txt"].Err)
	}
	if events["update.txt"].State != SyncItemDone {
		t.Fatalf("update.txt state = %v, want Done (err=%s)", events["update.txt"].State, events["update.txt"].Err)
	}
	// Because flaky.txt failed during the copy phase, the delete phase must be
	// skipped so old-dir/remove.txt is NOT deleted yet.
	if events["old-dir/remove.txt"].State != SyncItemFailed {
		t.Fatalf("old-dir/remove.txt state = %v, want Failed (skipped because copy failed)", events["old-dir/remove.txt"].State)
	}
	if _, exists := serverB.nodes["/b/old-dir/remove.txt"]; !exists {
		t.Fatal("old-dir/remove.txt was deleted despite copy failure in same run")
	}
	// Unselected files must not be touched.
	if _, exists := serverB.nodes["/b/skip-me.txt"]; exists {
		t.Fatal("unselected skip-me.txt was copied")
	}
	if _, exists := serverB.nodes["/b/old-dir/keep.txt"]; !exists {
		t.Fatal("unselected old-dir/keep.txt was deleted")
	}
	// Updated content and modTime must match source.
	gotUpdate := serverB.nodes["/b/update.txt"]
	if gotUpdate == nil || string(gotUpdate.data) != "v2-bytes" {
		t.Fatalf("update.txt on B = %+v, want v2-bytes", gotUpdate)
	}
	if !gotUpdate.modTime.Equal(tNew) {
		t.Fatalf("update.txt modTime = %v, want %v", gotUpdate.modTime, tNew)
	}

	// Retry only the failed item flaky.txt after clearing the simulated error.
	delete(serverB.failWrite, "/b/flaky.txt")
	var retryPlan []SyncPlanItem
	for _, item := range plan {
		if ev, ok := events[item.RelPath]; ok && ev.State == SyncItemFailed && item.RelPath == "flaky.txt" {
			retryPlan = append(retryPlan, item)
		}
	}
	retrySummary := ExecuteSync(context.Background(), sideA, sideB, retryPlan, func(ev SyncItemEvent) {
		events[ev.RelPath] = ev
	})
	if retrySummary.Failed != 0 || retrySummary.Succeeded != 1 {
		t.Fatalf("retry summary = %+v, want 1 succeeded, 0 failed", retrySummary)
	}
	if got := serverB.nodes["/b/flaky.txt"]; got == nil || string(got.data) != "retry-payload" {
		t.Fatalf("flaky.txt on B = %+v, want retry-payload", got)
	}

	// Once copies succeed cleanly, a fresh compare + selective delete removes
	// old-dir/remove.txt while keeping unchecked old-dir/keep.txt and non-empty old-dir.
	res2, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories second: %v", err)
	}
	plan2 := BuildSyncPlan(res2, SyncAToB, true)
	for i := range plan2 {
		if plan2[i].RelPath == "skip-me.txt" || plan2[i].RelPath == "old-dir/keep.txt" {
			plan2[i].Selected = false
		}
	}
	events2 := map[string]SyncItemEvent{}
	ExecuteSync(context.Background(), sideA, sideB, plan2, func(ev SyncItemEvent) {
		events2[ev.RelPath] = ev
	})
	if events2["old-dir/remove.txt"].State != SyncItemDone {
		t.Fatalf("clean run old-dir/remove.txt state = %v, want Done", events2["old-dir/remove.txt"].State)
	}
	if _, exists := serverB.nodes["/b/old-dir/remove.txt"]; exists {
		t.Fatal("expected old-dir/remove.txt deleted on clean run")
	}
	if _, exists := serverB.nodes["/b/old-dir/keep.txt"]; !exists {
		t.Fatal("unchecked old-dir/keep.txt must remain intact")
	}
}

func TestDirSyncLocalToRemoteRoundTrip(t *testing.T) {
	localDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(localDir, "docs", "readme.txt")
	if err := os.WriteFile(filePath, []byte("local-body"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixed := time.Unix(1700002000, 0)
	_ = os.Chtimes(filePath, fixed, fixed)

	remoteFS := newSyncMemFS()
	remoteFS.addDir("/remote")

	sideA := SyncSide{Root: localDir, Local: true}
	sideB := SyncSide{Root: "/remote", OpenRemote: remoteFS.open}

	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, false)
	summary := ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	if summary.Failed != 0 || summary.Succeeded != 2 { // docs dir + docs/readme.txt
		t.Fatalf("summary = %+v, want 2 succeeded, 0 failed", summary)
	}

	// Re-compare immediately: should report zero differences.
	res2, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("re-compare: %v", err)
	}
	if len(res2.Records) != 0 {
		t.Fatalf("expected 0 diffs after sync, got %+v", res2.Records)
	}
}

func TestDirSyncIncompleteSourceDisablesDestinationDeletion(t *testing.T) {
	t0 := time.Unix(1700003000, 0)

	// Case 1: unreadable subfolder on source A (SummaryA.Failed > 0).
	serverA := newSyncMemFS()
	serverA.addFile("/a/ok.txt", "ok", t0)
	serverA.addFile("/a/secret/important.txt", "keep-me", t0)
	serverA.failReadDir["/a/secret"] = errors.New("permission denied")

	serverB := newSyncMemFS()
	serverB.addFile("/b/ok.txt", "ok", t0)
	serverB.addFile("/b/secret/important.txt", "keep-me", t0)
	serverB.addFile("/b/extra.txt", "extra", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: serverA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: serverB.open}

	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	if !res.SourceIncomplete(SyncAToB) {
		t.Fatalf("expected SourceIncomplete(SyncAToB) = true (summaryA=%+v)", res.SummaryA)
	}
	if res.SourceIncomplete(SyncBToA) {
		t.Fatalf("expected SourceIncomplete(SyncBToA) = false (summaryB=%+v)", res.SummaryB)
	}
	// Even when deleteExtra=true is requested, A->B must NOT schedule deletions
	// because A's inventory is incomplete.
	planAB := BuildSyncPlan(res, SyncAToB, true)
	for _, item := range planAB {
		if item.Action == SyncActionDelete || (item.Status == DiffMissing && item.Selected) {
			t.Fatalf("incomplete source scheduled deletion for %+v", item)
		}
	}

	// Case 2: truncated source scan (MaxEntries hit).
	serverA2 := newSyncMemFS()
	serverA2.addFile("/a/1.txt", "1", t0)
	serverA2.addFile("/a/2.txt", "2", t0)
	serverA2.addFile("/a/3.txt", "3", t0)
	serverB2 := newSyncMemFS()
	serverB2.addFile("/b/1.txt", "1", t0)
	serverB2.addFile("/b/2.txt", "2", t0)
	serverB2.addFile("/b/3.txt", "3", t0)
	resTrunc, err := CompareDirectories(context.Background(),
		SyncSide{Root: "/a", OpenRemote: serverA2.open},
		SyncSide{Root: "/b", OpenRemote: serverB2.open},
		CompareOptions{MaxEntries: 1},
	)
	if err != nil {
		t.Fatalf("CompareDirectories truncated: %v", err)
	}
	if !resTrunc.SourceIncomplete(SyncAToB) {
		t.Fatalf("expected truncated walk to mark SourceIncomplete=true (summaryA=%+v)", resTrunc.SummaryA)
	}
	planTrunc := BuildSyncPlan(resTrunc, SyncAToB, true)
	for _, item := range planTrunc {
		if item.Action == SyncActionDelete {
			t.Fatalf("truncated source scheduled deletion for %+v", item)
		}
	}
}

func TestDirSyncUnreadableSourceDirCollidingWithDestFile(t *testing.T) {
	t0 := time.Unix(1700004000, 0)

	// Source A has an unreadable directory "collision"; Dest B has a regular file "collision".
	serverA := newSyncMemFS()
	serverA.addDir("/a/collision")
	serverA.addFile("/a/collision/hidden.txt", "secret", t0)
	serverA.failReadDir["/a/collision"] = errors.New("permission denied")

	serverB := newSyncMemFS()
	serverB.addFile("/b/collision", "precious-dest-file", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: serverA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: serverB.open}

	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	if !res.SourceDirUnreadable(SyncAToB, "collision") {
		t.Fatalf("expected SourceDirUnreadable(SyncAToB, collision) = true (unreadable=%v)", res.UnreadableDirsA)
	}

	// Even with deleteExtra=false, BuildSyncPlan must NOT select a destructive
	// type replacement that would remove /b/collision while /a/collision cannot be read.
	plan := BuildSyncPlan(res, SyncAToB, false)
	if len(plan) != 1 || plan[0].RelPath != "collision" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if plan[0].Action != SyncActionNone || plan[0].Selected {
		t.Fatalf("unreadable source dir collision must not be actionable: %+v", plan[0])
	}

	// Defense-in-depth: even if a caller forces ExecuteSync with TypeMismatch=true
	// against an unreadable source directory, ExecuteSync must refuse before
	// removing /b/collision.
	forced := plan[0]
	forced.Action = SyncActionUpdate
	forced.Selected = true
	summary := ExecuteSync(context.Background(), sideA, sideB, []SyncPlanItem{forced}, nil)
	if summary.Failed != 1 || summary.Succeeded != 0 {
		t.Fatalf("forced execute summary = %+v, want 1 failed, 0 succeeded", summary)
	}
	got := serverB.nodes["/b/collision"]
	if got == nil || got.isDir || string(got.data) != "precious-dest-file" {
		t.Fatalf("/b/collision was damaged: %+v", got)
	}
}

func TestDirSyncDeleteValidatesDestinationIdentityOnRetry(t *testing.T) {
	t0 := time.Unix(1700004500, 0)
	tModified := t0.Add(30 * time.Second)

	serverA := newSyncMemFS()
	serverA.addDir("/a")
	serverB := newSyncMemFS()
	serverB.addFile("/b/extra.txt", "old", t0)
	serverB.failRemove["/b/extra.txt"] = errors.New("temporary busy")

	sideA := SyncSide{Root: "/a", OpenRemote: serverA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: serverB.open}

	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, true)

	// First attempt fails to delete /b/extra.txt.
	first := ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	if first.Failed != 1 || first.Succeeded != 0 {
		t.Fatalf("first summary = %+v, want 1 failed", first)
	}

	// Destination file changes before the retry.
	delete(serverB.failRemove, "/b/extra.txt")
	serverB.addFile("/b/extra.txt", "newly-written-important-content", tModified)

	var lastEv SyncItemEvent
	retry := ExecuteSync(context.Background(), sideA, sideB, plan, func(ev SyncItemEvent) {
		lastEv = ev
	})
	if retry.Failed != 1 || retry.Succeeded != 0 {
		t.Fatalf("retry summary = %+v, want 1 failed, 0 succeeded", retry)
	}
	if !strings.Contains(lastEv.Err, ErrSyncDestChanged.Error()) {
		t.Fatalf("retry err = %q, want %q", lastEv.Err, ErrSyncDestChanged.Error())
	}
	got := serverB.nodes["/b/extra.txt"]
	if got == nil || string(got.data) != "newly-written-important-content" {
		t.Fatalf("modified destination file was deleted or altered: %+v", got)
	}
}

func TestDirSyncTypeReplacementPreservesAndRestoresOnFailure(t *testing.T) {
	t0 := time.Unix(1700005000, 0)

	// Direction 1: replacing a destination FILE with a source DIRECTORY.
	// 1a) Staging Mkdir fails -> existing destination file must remain intact.
	srcA := newSyncMemFS()
	srcA.addDir("/a/swap")
	dstB := newSyncMemFS()
	dstB.addFile("/b/swap", "original-dest-file", t0)
	dstB.failStageMk = errors.New("no space for mkdir")

	sideA := SyncSide{Root: "/a", OpenRemote: srcA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: dstB.open}
	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories file->dir: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, false)
	summary := ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	if summary.Failed != 1 || summary.Succeeded != 0 {
		t.Fatalf("file->dir staging failure summary = %+v, want 1 failed", summary)
	}
	if got := dstB.nodes["/b/swap"]; got == nil || got.isDir || string(got.data) != "original-dest-file" {
		t.Fatalf("existing file lost when staging mkdir failed: %+v", got)
	}

	// 1b) Staging Mkdir succeeds and existing file is moved aside, then
	// publishing stageDir -> /b/swap fails -> existing file MUST be restored!
	dstB.failStageMk = nil
	dstB.failStagePub = errors.New("publish rename failed")
	summary = ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	if summary.Failed != 1 || summary.Succeeded != 0 {
		t.Fatalf("file->dir publish failure summary = %+v, want 1 failed", summary)
	}
	if got := dstB.nodes["/b/swap"]; got == nil || got.isDir || string(got.data) != "original-dest-file" {
		t.Fatalf("existing file was not restored after publish failure: %+v", got)
	}

	// 1c) Clearing the publish error allows clean replacement.
	dstB.failStagePub = nil
	summary = ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	if summary.Failed != 0 || summary.Succeeded != 1 {
		t.Fatalf("file->dir success summary = %+v, want 1 succeeded", summary)
	}
	if got := dstB.nodes["/b/swap"]; got == nil || !got.isDir {
		t.Fatalf("expected /b/swap to become directory, got %+v", got)
	}

	// Direction 2: replacing an empty destination DIRECTORY with a source FILE.
	// 2a) Opening/staging the replacement file fails -> existing directory must remain intact.
	srcA2 := newSyncMemFS()
	srcA2.addFile("/a/swap", "replacement-file-body", t0)
	dstB2 := newSyncMemFS()
	dstB2.addDir("/b/swap")
	dstB2.failOpen["*stage*"] = errors.New("disk full opening stage")

	sideA2 := SyncSide{Root: "/a", OpenRemote: srcA2.open}
	sideB2 := SyncSide{Root: "/b", OpenRemote: dstB2.open}
	res2, err := CompareDirectories(context.Background(), sideA2, sideB2, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories dir->file: %v", err)
	}
	plan2 := BuildSyncPlan(res2, SyncAToB, false)
	summary = ExecuteSync(context.Background(), sideA2, sideB2, plan2, nil)
	if summary.Failed != 1 || summary.Succeeded != 0 {
		t.Fatalf("dir->file stage open failure summary = %+v, want 1 failed", summary)
	}
	if got := dstB2.nodes["/b/swap"]; got == nil || !got.isDir {
		t.Fatalf("existing directory was removed before staging file: %+v", got)
	}

	// 2b) Staged file copies completely and directory is moved aside, then
	// publishing stageFile -> /b/swap fails -> directory MUST be restored!
	delete(dstB2.failOpen, "*stage*")
	dstB2.failStagePub = errors.New("publish rename failed")
	summary = ExecuteSync(context.Background(), sideA2, sideB2, plan2, nil)
	if summary.Failed != 1 || summary.Succeeded != 0 {
		t.Fatalf("dir->file publish failure summary = %+v, want 1 failed", summary)
	}
	if got := dstB2.nodes["/b/swap"]; got == nil || !got.isDir {
		t.Fatalf("existing directory was not restored after publish failure: %+v", got)
	}

	// 2c) Clearing the publish error allows clean replacement.
	dstB2.failStagePub = nil
	summary = ExecuteSync(context.Background(), sideA2, sideB2, plan2, nil)
	if summary.Failed != 0 || summary.Succeeded != 1 {
		t.Fatalf("dir->file success summary = %+v, want 1 succeeded", summary)
	}
	if got := dstB2.nodes["/b/swap"]; got == nil || got.isDir || string(got.data) != "replacement-file-body" {
		t.Fatalf("expected /b/swap to become file, got %+v", got)
	}
}

func TestDirSyncPublishBoundaryDetectsEditsDuringStaging(t *testing.T) {
	t0 := time.Unix(1700006000, 0)
	tSrc := t0.Add(60 * time.Second)
	tConcurrent := t0.Add(120 * time.Second)

	// Case A: SyncActionUpdate — destination is modified while replacement is staged.
	srcA := newSyncMemFS()
	srcA.addFile("/a/doc.txt", "from-source", tSrc)
	dstB := newSyncMemFS()
	dstB.addFile("/b/doc.txt", "before", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: srcA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: dstB.open}
	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, false)

	// Simulate another client editing /b/doc.txt right after stage bytes finish writing.
	dstB.onStageClose = func(string) {
		dstB.addFile("/b/doc.txt", "concurrent-edit-during-staging", tConcurrent)
	}
	var lastEv SyncItemEvent
	summary := ExecuteSync(context.Background(), sideA, sideB, plan, func(ev SyncItemEvent) {
		lastEv = ev
	})
	if summary.Failed != 1 || summary.Succeeded != 0 {
		t.Fatalf("mid-staging edit summary = %+v, want 1 failed, 0 succeeded", summary)
	}
	if !strings.Contains(lastEv.Err, ErrSyncDestChanged.Error()) {
		t.Fatalf("mid-staging edit err = %q, want %q", lastEv.Err, ErrSyncDestChanged.Error())
	}
	if got := dstB.nodes["/b/doc.txt"]; got == nil || string(got.data) != "concurrent-edit-during-staging" {
		t.Fatalf("concurrent edit was clobbered: %+v", got)
	}
	for p := range dstB.nodes {
		if strings.Contains(path.Base(p), ".part") {
			t.Fatalf("leftover stage file %q after conflict", p)
		}
	}

	// Case B: SyncActionCopy (new entry expected absent) — destination file is
	// created by another client while the copy is staged.
	srcA2 := newSyncMemFS()
	srcA2.addFile("/a/fresh.txt", "from-source", tSrc)
	dstB2 := newSyncMemFS()
	dstB2.addDir("/b")

	sideA2 := SyncSide{Root: "/a", OpenRemote: srcA2.open}
	sideB2 := SyncSide{Root: "/b", OpenRemote: dstB2.open}
	res2, err := CompareDirectories(context.Background(), sideA2, sideB2, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories new: %v", err)
	}
	plan2 := BuildSyncPlan(res2, SyncAToB, false)

	dstB2.onStageClose = func(string) {
		dstB2.addFile("/b/fresh.txt", "created-by-other-client", tConcurrent)
	}
	lastEv = SyncItemEvent{}
	summary2 := ExecuteSync(context.Background(), sideA2, sideB2, plan2, func(ev SyncItemEvent) {
		lastEv = ev
	})
	if summary2.Failed != 1 || summary2.Succeeded != 0 {
		t.Fatalf("mid-staging create summary = %+v, want 1 failed, 0 succeeded", summary2)
	}
	if !strings.Contains(lastEv.Err, ErrSyncDestChanged.Error()) {
		t.Fatalf("mid-staging create err = %q, want %q", lastEv.Err, ErrSyncDestChanged.Error())
	}
	if got := dstB2.nodes["/b/fresh.txt"]; got == nil || string(got.data) != "created-by-other-client" {
		t.Fatalf("concurrently created file was clobbered: %+v", got)
	}
}

func TestDirSyncFileToDirSubtreePreservesOriginalOnChildFailureAndCancel(t *testing.T) {
	t0 := time.Unix(1700007000, 0)

	// Source A has directory "swap" with nested children; Dest B has regular file "swap".
	srcA := newSyncMemFS()
	srcA.addFile("/a/swap/sub/ok.txt", "ok-payload", t0)
	srcA.addFile("/a/swap/bad.txt", "bad-payload", t0)

	dstB := newSyncMemFS()
	dstB.addFile("/b/swap", "original-file", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: srcA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: dstB.open}
	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, false)
	if len(plan) != 4 {
		t.Fatalf("expected 4 plan items (swap, swap/sub, swap/bad.txt, swap/sub/ok.txt), got %d: %+v", len(plan), plan)
	}

	assertNoLeftovers := func(fs *syncMemFS) {
		t.Helper()
		for p := range fs.nodes {
			if strings.Contains(p, ".part") || strings.Contains(p, ".old") {
				t.Fatalf("leftover temporary entry %q", p)
			}
		}
	}

	// Case 1: a selected child becomes unreadable after comparison.
	// The original destination file /b/swap must remain untouched and staging cleaned up.
	srcA.failOpen["/a/swap/bad.txt"] = errors.New("permission denied")
	summary := ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	if summary.Failed != 4 || summary.Succeeded != 0 {
		t.Fatalf("unreadable child summary = %+v, want 4 failed, 0 succeeded", summary)
	}
	if got := dstB.nodes["/b/swap"]; got == nil || got.isDir || string(got.data) != "original-file" {
		t.Fatalf("original file was lost when child failed to read: %+v", got)
	}
	assertNoLeftovers(dstB)

	// Case 2: context is canceled mid-subtree after one child has been staged.
	delete(srcA.failOpen, "/a/swap/bad.txt")
	ctx, cancel := context.WithCancel(context.Background())
	dstB.onStageClose = func(string) {
		cancel()
	}
	summary = ExecuteSync(ctx, sideA, sideB, plan, nil)
	dstB.onStageClose = nil
	if !summary.Canceled || summary.Succeeded != 0 {
		t.Fatalf("canceled subtree summary = %+v, want Canceled=true, Succeeded=0", summary)
	}
	if got := dstB.nodes["/b/swap"]; got == nil || got.isDir || string(got.data) != "original-file" {
		t.Fatalf("original file was lost when subtree staging was canceled: %+v", got)
	}
	assertNoLeftovers(dstB)

	// Case 3: once all children succeed, the complete staged directory replaces /b/swap.
	summary = ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	if summary.Failed != 0 || summary.Succeeded != 4 {
		t.Fatalf("happy-path subtree summary = %+v, want 4 succeeded, 0 failed", summary)
	}
	if got := dstB.nodes["/b/swap"]; got == nil || !got.isDir {
		t.Fatalf("expected /b/swap to be a directory after publish, got %+v", got)
	}
	if got := dstB.nodes["/b/swap/sub/ok.txt"]; got == nil || string(got.data) != "ok-payload" {
		t.Fatalf("expected /b/swap/sub/ok.txt = ok-payload, got %+v", got)
	}
	if got := dstB.nodes["/b/swap/bad.txt"]; got == nil || string(got.data) != "bad-payload" {
		t.Fatalf("expected /b/swap/bad.txt = bad-payload, got %+v", got)
	}
	assertNoLeftovers(dstB)

	// Case 4: disjoint local-to-local destination follows the same subtree staging guarantee.
	localSrc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localSrc, "swap", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	localSrcOK := filepath.Join(localSrc, "swap", "sub", "ok.txt")
	localSrcBad := filepath.Join(localSrc, "swap", "bad.txt")
	if err := os.WriteFile(localSrcOK, []byte("ok-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(localSrcOK, t0, t0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localSrcBad, []byte("bad-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(localSrcBad, t0, t0); err != nil {
		t.Fatal(err)
	}
	localDst := t.TempDir()
	localSwap := filepath.Join(localDst, "swap")
	if err := os.WriteFile(localSwap, []byte("local-original"), 0o644); err != nil {
		t.Fatal(err)
	}
	localSrcSide := SyncSide{Root: localSrc, Local: true}
	localSide := SyncSide{Root: localDst, Local: true}
	localRes, err := CompareDirectories(context.Background(), localSrcSide, localSide, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories local: %v", err)
	}
	localPlan := BuildSyncPlan(localRes, SyncAToB, false)

	// Make swap/bad.txt unreadable/missing after compare so subtree staging fails mid-way.
	if err := os.Remove(localSrcBad); err != nil {
		t.Fatal(err)
	}
	localFail := ExecuteSync(context.Background(), localSrcSide, localSide, localPlan, nil)
	if localFail.Failed != 4 || localFail.Succeeded != 0 {
		t.Fatalf("local unreadable child summary = %+v, want 4 failed, 0 succeeded", localFail)
	}
	if got, err := os.ReadFile(localSwap); err != nil || string(got) != "local-original" {
		t.Fatalf("local original file damaged: %q (%v)", got, err)
	}
	entries, _ := os.ReadDir(localDst)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".motty-sync-") {
			t.Fatalf("leftover local staging entry %q after failure", e.Name())
		}
	}

	if err := os.WriteFile(localSrcBad, []byte("bad-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(localSrcBad, t0, t0); err != nil {
		t.Fatal(err)
	}
	localOK := ExecuteSync(context.Background(), localSrcSide, localSide, localPlan, nil)
	if localOK.Failed != 0 || localOK.Succeeded != 4 {
		t.Fatalf("local happy-path subtree summary = %+v, want 4 succeeded, 0 failed", localOK)
	}
	if got, err := os.ReadFile(filepath.Join(localSwap, "sub", "ok.txt")); err != nil || string(got) != "ok-payload" {
		t.Fatalf("local ok.txt = %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(localSwap, "bad.txt")); err != nil || string(got) != "bad-payload" {
		t.Fatalf("local bad.txt = %q (%v)", got, err)
	}
}

type failingInfoDirEntry struct {
	name  string
	isDir bool
	err   error
}

func (e failingInfoDirEntry) Name() string               { return e.name }
func (e failingInfoDirEntry) IsDir() bool                { return e.isDir }
func (e failingInfoDirEntry) Type() os.FileMode          { return 0 }
func (e failingInfoDirEntry) Info() (os.FileInfo, error) { return nil, e.err }

func TestDirSyncLocalEntryInfoFailureMarksIncompleteAndSuppressesDelete(t *testing.T) {
	t0 := time.Unix(1700007500, 0)

	localA := t.TempDir()
	if err := os.WriteFile(filepath.Join(localA, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(localA, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localA, "sub", "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	remoteB := newSyncMemFS()
	remoteB.addFile("/b/keep.txt", "keep", t0)
	remoteB.addFile("/b/vanishing.txt", "must-not-delete", t0)
	remoteB.addFile("/b/sub/ok.txt", "ok", t0)
	remoteB.addFile("/b/sub/vanishing-sub.txt", "must-not-delete-sub", t0)

	origReadDir := localSyncReadDir
	t.Cleanup(func() { localSyncReadDir = origReadDir })

	// Case 1: DirEntry.Info() fails on an entry in the local root directory.
	localSyncReadDir = func(dir string) ([]os.DirEntry, error) {
		entries, err := origReadDir(dir)
		if filepath.Clean(dir) == filepath.Clean(localA) {
			entries = append(entries, failingInfoDirEntry{name: "vanishing.txt", err: os.ErrPermission})
		}
		return entries, err
	}

	res, err := CompareDirectories(context.Background(),
		SyncSide{Root: localA, Local: true},
		SyncSide{Root: "/b", OpenRemote: remoteB.open},
		CompareOptions{},
	)
	if err != nil {
		t.Fatalf("CompareDirectories root info failure: %v", err)
	}
	if !res.SourceIncomplete(SyncAToB) || res.SummaryA.Failed == 0 {
		t.Fatalf("expected SourceIncomplete(SyncAToB)=true when DirEntry.Info fails (summaryA=%+v)", res.SummaryA)
	}
	plan := BuildSyncPlan(res, SyncAToB, true)
	for _, item := range plan {
		if item.Action == SyncActionDelete {
			t.Fatalf("incomplete local root scan scheduled deletion for %+v", item)
		}
	}

	// Case 2: DirEntry.Info() fails on an entry in a nested local subdirectory.
	localSyncReadDir = func(dir string) ([]os.DirEntry, error) {
		entries, err := origReadDir(dir)
		if filepath.Clean(dir) == filepath.Clean(filepath.Join(localA, "sub")) {
			entries = append(entries, failingInfoDirEntry{name: "vanishing-sub.txt", err: os.ErrNotExist})
		}
		return entries, err
	}
	resSub, err := CompareDirectories(context.Background(),
		SyncSide{Root: localA, Local: true},
		SyncSide{Root: "/b", OpenRemote: remoteB.open},
		CompareOptions{},
	)
	if err != nil {
		t.Fatalf("CompareDirectories sub info failure: %v", err)
	}
	if !resSub.SourceIncomplete(SyncAToB) || !resSub.SourceDirUnreadable(SyncAToB, "sub") {
		t.Fatalf("expected incomplete sub scan (summaryA=%+v, unreadableA=%v)", resSub.SummaryA, resSub.UnreadableDirsA)
	}
	planSub := BuildSyncPlan(resSub, SyncAToB, true)
	for _, item := range planSub {
		if item.Action == SyncActionDelete {
			t.Fatalf("incomplete local sub scan scheduled deletion for %+v", item)
		}
	}
}

func TestDirSyncDirToFileReplacementTreatsDescendantsAsUnit(t *testing.T) {
	t0 := time.Unix(1700007800, 0)

	// Source A has regular file "x"; Dest B has directory "x" containing "x/old" and "x/sub/deep.txt".
	srcA := newSyncMemFS()
	srcA.addFile("/a/x", "replacement-file-x", t0)

	dstB := newSyncMemFS()
	dstB.addFile("/b/x/old", "precious-old", t0)
	dstB.addFile("/b/x/sub/deep.txt", "precious-deep", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: srcA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: dstB.open}
	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, true)
	if len(plan) != 4 {
		t.Fatalf("expected 4 plan items (x, x/old, x/sub, x/sub/deep.txt), got %d: %+v", len(plan), plan)
	}

	assertOldTreeIntact := func() {
		t.Helper()
		if got := dstB.nodes["/b/x"]; got == nil || !got.isDir {
			t.Fatalf("/b/x should remain a directory, got %+v", got)
		}
		if got := dstB.nodes["/b/x/old"]; got == nil || string(got.data) != "precious-old" {
			t.Fatalf("/b/x/old was deleted or modified: %+v", got)
		}
		if got := dstB.nodes["/b/x/sub/deep.txt"]; got == nil || string(got.data) != "precious-deep" {
			t.Fatalf("/b/x/sub/deep.txt was deleted or modified: %+v", got)
		}
		for p := range dstB.nodes {
			if strings.Contains(p, ".part") || strings.Contains(p, ".old") {
				t.Fatalf("leftover temp entry %q", p)
			}
		}
	}

	// Case 1: one descendant (x/sub/deep.txt) is unselected -> replacement must
	// fail on non-empty directory AND must NOT delete selected sibling x/old.
	partialPlan := slices.Clone(plan)
	for i := range partialPlan {
		if partialPlan[i].RelPath == "x/sub/deep.txt" {
			partialPlan[i].Selected = false
		}
	}
	s1 := ExecuteSync(context.Background(), sideA, sideB, partialPlan, nil)
	if s1.Succeeded != 0 || s1.Failed != 3 {
		t.Fatalf("partial selection summary = %+v, want 0 succeeded, 3 failed", s1)
	}
	assertOldTreeIntact()

	// Case 2: all descendants selected, but source file x is unreadable ->
	// whole unit fails and x/old is NOT deleted.
	srcA.failOpen["/a/x"] = errors.New("permission denied")
	s2 := ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	delete(srcA.failOpen, "/a/x")
	if s2.Succeeded != 0 || s2.Failed != 4 {
		t.Fatalf("unreadable source summary = %+v, want 0 succeeded, 4 failed", s2)
	}
	assertOldTreeIntact()

	// Case 3: staging succeeds and directory is moved aside, then publishing
	// stageFile -> /b/x fails -> old tree (including x/old) MUST be restored!
	dstB.failStagePub = errors.New("rename failed")
	s3 := ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	dstB.failStagePub = nil
	if s3.Succeeded != 0 || s3.Failed != 4 {
		t.Fatalf("publish failure summary = %+v, want 0 succeeded, 4 failed", s3)
	}
	assertOldTreeIntact()

	// Case 4: all descendants selected and publish succeeds -> file x replaces
	// directory x atomically and old descendants are cleaned up after publish.
	s4 := ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	if s4.Succeeded != 4 || s4.Failed != 0 {
		t.Fatalf("happy-path dir->file summary = %+v, want 4 succeeded, 0 failed", s4)
	}
	if got := dstB.nodes["/b/x"]; got == nil || got.isDir || string(got.data) != "replacement-file-x" {
		t.Fatalf("expected /b/x to be regular file replacement-file-x, got %+v", got)
	}
	if _, exists := dstB.nodes["/b/x/old"]; exists {
		t.Fatal("expected /b/x/old to be removed after successful publish")
	}
	for p := range dstB.nodes {
		if strings.Contains(p, ".part") || strings.Contains(p, ".old") {
			t.Fatalf("leftover temp entry %q after publish", p)
		}
	}

	// Case 5: disjoint local-to-local destination preserves x/old when replacement fails.
	localSrc := t.TempDir()
	if err := os.WriteFile(filepath.Join(localSrc, "x"), []byte("replacement-file-x"), 0o644); err != nil {
		t.Fatal(err)
	}
	localDst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localDst, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDst, "x", "old"), []byte("local-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDst, "x", "keep"), []byte("local-keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	localSrcSide := SyncSide{Root: localSrc, Local: true}
	localSide := SyncSide{Root: localDst, Local: true}
	localRes, err := CompareDirectories(context.Background(), localSrcSide, localSide, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories local: %v", err)
	}
	localPlan := BuildSyncPlan(localRes, SyncAToB, true)
	for i := range localPlan {
		if localPlan[i].RelPath == "x/keep" {
			localPlan[i].Selected = false
		}
	}
	sLocal := ExecuteSync(context.Background(), localSrcSide, localSide, localPlan, nil)
	if sLocal.Succeeded != 0 || sLocal.Failed != 2 {
		t.Fatalf("local partial dir->file summary = %+v, want 0 succeeded, 2 failed", sLocal)
	}
	if got, err := os.ReadFile(filepath.Join(localDst, "x", "old")); err != nil || string(got) != "local-old" {
		t.Fatalf("local x/old was damaged: %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(localDst, "x", "keep")); err != nil || string(got) != "local-keep" {
		t.Fatalf("local x/keep was damaged: %q (%v)", got, err)
	}
}

func TestDirSyncSkippedSymlinkProtectsDescendantsInBothDirections(t *testing.T) {
	t0 := time.Unix(1700008200, 0)

	// Side A has symlink /a/x; Side B has directory /b/x containing /b/x/old
	// plus an unrelated extra file /b/extra.txt.
	fsA := newSyncMemFS()
	fsA.addSymlink("/a/x")
	fsA.addFile("/a/keep.txt", "same", t0)

	fsB := newSyncMemFS()
	fsB.addFile("/b/x/old", "precious-b-old", t0)
	fsB.addFile("/b/extra.txt", "unrelated-extra", t0)
	fsB.addFile("/b/keep.txt", "same", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: fsA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: fsB.open}
	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	if !res.PathProtectedBySkip("x") || !res.PathProtectedBySkip("x/old") {
		t.Fatalf("expected x and x/old to be protected by skipped symlink (SkippedPathsA=%v)", res.SkippedPathsA)
	}
	if res.PathProtectedBySkip("extra.txt") {
		t.Fatal("unrelated extra.txt must not be marked protected by skip")
	}

	// Direction A -> B with Delete extra enabled: x and x/old MUST NOT be scheduled
	// for deletion, while unrelated extra.txt can still be deleted.
	planAB := BuildSyncPlan(res, SyncAToB, true)
	for _, item := range planAB {
		switch item.RelPath {
		case "x", "x/old":
			if item.Action != SyncActionNone || item.Selected {
				t.Fatalf("A->B must protect skipped symlink path %+v", item)
			}
		case "extra.txt":
			if item.Action != SyncActionDelete || !item.Selected {
				t.Fatalf("A->B expected extra.txt scheduled for delete, got %+v", item)
			}
		}
	}
	sumAB := ExecuteSync(context.Background(), sideA, sideB, planAB, nil)
	if sumAB.Succeeded != 1 || sumAB.Failed != 0 {
		t.Fatalf("A->B summary = %+v, want 1 succeeded (extra.txt), 0 failed", sumAB)
	}
	if got := fsB.nodes["/b/x/old"]; got == nil || string(got.data) != "precious-b-old" {
		t.Fatalf("/b/x/old was deleted or modified despite symlink A/x: %+v", got)
	}
	if _, exists := fsB.nodes["/b/extra.txt"]; exists {
		t.Fatal("expected unrelated /b/extra.txt to be deleted")
	}

	// Direction B -> A: x and x/old must also be non-actionable so B never copies
	// over or descends through symlink A/x.
	planBA := BuildSyncPlan(res, SyncBToA, true)
	for _, item := range planBA {
		if item.RelPath == "x" || item.RelPath == "x/old" {
			if item.Action != SyncActionNone || item.Selected {
				t.Fatalf("B->A must protect skipped symlink path %+v", item)
			}
		}
	}

	// Symmetric check: B/y is a symlink while A/y contains A/y/old.
	fsA2 := newSyncMemFS()
	fsA2.addFile("/a/y/old", "precious-a-old", t0)
	fsB2 := newSyncMemFS()
	fsB2.addSymlink("/b/y")

	sideA2 := SyncSide{Root: "/a", OpenRemote: fsA2.open}
	sideB2 := SyncSide{Root: "/b", OpenRemote: fsB2.open}
	res2, err := CompareDirectories(context.Background(), sideA2, sideB2, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories reverse: %v", err)
	}
	for _, dir := range []SyncDirection{SyncAToB, SyncBToA} {
		for _, item := range BuildSyncPlan(res2, dir, true) {
			if item.Action != SyncActionNone || item.Selected {
				t.Fatalf("dir=%v must protect skipped symlink path %+v", dir, item)
			}
		}
	}
	ExecuteSync(context.Background(), sideB2, sideA2, BuildSyncPlan(res2, SyncBToA, true), nil)
	if got := fsA2.nodes["/a/y/old"]; got == nil || string(got.data) != "precious-a-old" {
		t.Fatalf("/a/y/old was damaged despite symlink B/y: %+v", got)
	}
}

func TestDirSyncTruncatedOrModifiedSourcePreservesDestinationTree(t *testing.T) {
	t0 := time.Unix(1700008500, 0)
	tNew := t0.Add(60 * time.Second)

	// Case 1: 12-byte A/x truncated to zero AFTER Compare must NOT replace B/x
	// directory (and B/x/old) with an empty file or report any success.
	srcA := newSyncMemFS()
	srcA.addFile("/a/x", "0123456789ab", t0)
	dstB := newSyncMemFS()
	dstB.addFile("/b/x/old", "precious-old", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: srcA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: dstB.open}
	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, true)
	if len(plan) != 2 {
		t.Fatalf("expected 2 items (x and x/old), got %+v", plan)
	}

	// Truncate A/x to 0 bytes (even with same mtime) after Compare.
	srcA.addFile("/a/x", "", t0)
	var errs []string
	sum1 := ExecuteSync(context.Background(), sideA, sideB, plan, func(ev SyncItemEvent) {
		if ev.State == SyncItemFailed {
			errs = append(errs, ev.Err)
		}
	})
	if sum1.Succeeded != 0 || sum1.Failed != 2 {
		t.Fatalf("truncated source before copy summary = %+v, want 0 succeeded, 2 failed", sum1)
	}
	if len(errs) == 0 || !strings.Contains(errs[0], ErrSyncSourceChanged.Error()) {
		t.Fatalf("expected ErrSyncSourceChanged, got %v", errs)
	}
	if got := dstB.nodes["/b/x"]; got == nil || !got.isDir {
		t.Fatalf("/b/x directory was destroyed when A/x truncated: %+v", got)
	}
	if got := dstB.nodes["/b/x/old"]; got == nil || string(got.data) != "precious-old" {
		t.Fatalf("/b/x/old was lost when A/x truncated: %+v", got)
	}

	// Case 2: A/x truncated DURING staging (right before publish) must also abort
	// and preserve B/x and B/x/old.
	srcA.addFile("/a/x", "0123456789ab", t0)
	dstB.onStageClose = func(string) {
		srcA.addFile("/a/x", "", tNew)
	}
	sum2 := ExecuteSync(context.Background(), sideA, sideB, plan, nil)
	dstB.onStageClose = nil
	if sum2.Succeeded != 0 || sum2.Failed != 2 {
		t.Fatalf("truncated source mid-staging summary = %+v, want 0 succeeded, 2 failed", sum2)
	}
	if got := dstB.nodes["/b/x"]; got == nil || !got.isDir {
		t.Fatalf("/b/x directory was destroyed on mid-staging source change: %+v", got)
	}
	if got := dstB.nodes["/b/x/old"]; got == nil || string(got.data) != "precious-old" {
		t.Fatalf("/b/x/old was lost on mid-staging source change: %+v", got)
	}
	for p := range dstB.nodes {
		if strings.Contains(p, ".part") || strings.Contains(p, ".old") {
			t.Fatalf("leftover temp entry %q", p)
		}
	}

	// Case 3: regular file update where 12-byte source is truncated to zero after
	// Compare must preserve the existing destination file.
	srcA3 := newSyncMemFS()
	srcA3.addFile("/a/doc.txt", "0123456789ab", tNew)
	dstB3 := newSyncMemFS()
	dstB3.addFile("/b/doc.txt", "existing-dest-content", t0)
	sideA3 := SyncSide{Root: "/a", OpenRemote: srcA3.open}
	sideB3 := SyncSide{Root: "/b", OpenRemote: dstB3.open}
	res3, err := CompareDirectories(context.Background(), sideA3, sideB3, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories doc.txt: %v", err)
	}
	plan3 := BuildSyncPlan(res3, SyncAToB, false)
	srcA3.addFile("/a/doc.txt", "", tNew)
	sum3 := ExecuteSync(context.Background(), sideA3, sideB3, plan3, nil)
	if sum3.Succeeded != 0 || sum3.Failed != 1 {
		t.Fatalf("regular file truncated source summary = %+v, want 0 succeeded, 1 failed", sum3)
	}
	if got := dstB3.nodes["/b/doc.txt"]; got == nil || string(got.data) != "existing-dest-content" {
		t.Fatalf("/b/doc.txt was overwritten by truncated source: %+v", got)
	}

	// Case 4: disjoint local-to-local Dir->File replacement with truncated source.
	localSrc := t.TempDir()
	localSrcX := filepath.Join(localSrc, "x")
	if err := os.WriteFile(localSrcX, []byte("0123456789ab"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(localSrcX, t0, t0); err != nil {
		t.Fatal(err)
	}
	localDst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localDst, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDst, "x", "old"), []byte("local-precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	localSrcSide := SyncSide{Root: localSrc, Local: true}
	localSide := SyncSide{Root: localDst, Local: true}
	res4, err := CompareDirectories(context.Background(), localSrcSide, localSide, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories local: %v", err)
	}
	plan4 := BuildSyncPlan(res4, SyncAToB, true)
	if err := os.WriteFile(localSrcX, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(localSrcX, t0, t0); err != nil {
		t.Fatal(err)
	}
	sum4 := ExecuteSync(context.Background(), localSrcSide, localSide, plan4, nil)
	if sum4.Succeeded != 0 || sum4.Failed != 2 {
		t.Fatalf("local truncated source summary = %+v, want 0 succeeded, 2 failed", sum4)
	}
	if got, err := os.ReadFile(filepath.Join(localDst, "x", "old")); err != nil || string(got) != "local-precious" {
		t.Fatalf("local x/old damaged when source truncated: %q (%v)", got, err)
	}
}

func TestDirSyncCaseAliasingPathsProtectedInBothDirections(t *testing.T) {
	t0 := time.Unix(1700009000, 0)

	// Case 1: A/Docs/a.txt vs B/docs/a.txt (directory names differ only in case)
	// plus an unrelated extra file B/extra.txt.
	fsA := newSyncMemFS()
	fsA.addFile("/a/Docs/a.txt", "from-a", t0)
	fsA.addFile("/a/keep.txt", "same", t0)

	fsB := newSyncMemFS()
	fsB.addFile("/b/docs/a.txt", "precious-b", t0)
	fsB.addFile("/b/extra.txt", "unrelated", t0)
	fsB.addFile("/b/keep.txt", "same", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: fsA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: fsB.open}
	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	for _, rel := range []string{"Docs", "Docs/a.txt", "docs", "docs/a.txt"} {
		if !res.PathHasCaseConflict(rel) {
			t.Fatalf("expected PathHasCaseConflict(%q)=true (conflicts=%v)", rel, res.CaseConflictPaths)
		}
	}
	if res.PathHasCaseConflict("extra.txt") {
		t.Fatal("unrelated extra.txt must not be marked as case conflict")
	}

	// Both directions with Delete extra enabled must keep all case-aliased paths
	// non-actionable while allowing unrelated extra.txt to be deleted.
	for _, dir := range []SyncDirection{SyncAToB, SyncBToA} {
		for _, item := range BuildSyncPlan(res, dir, true) {
			switch item.RelPath {
			case "Docs", "Docs/a.txt", "docs", "docs/a.txt":
				if item.Action != SyncActionNone || item.Selected {
					t.Fatalf("dir=%v must keep case-aliased %+v non-actionable", dir, item)
				}
			}
		}
	}
	sum := ExecuteSync(context.Background(), sideA, sideB, BuildSyncPlan(res, SyncAToB, true), nil)
	if sum.Succeeded != 1 || sum.Failed != 0 {
		t.Fatalf("A->B summary = %+v, want 1 succeeded (extra.txt), 0 failed", sum)
	}
	if got := fsB.nodes["/b/docs/a.txt"]; got == nil || string(got.data) != "precious-b" {
		t.Fatalf("/b/docs/a.txt was damaged despite case conflict: %+v", got)
	}
	if _, exists := fsB.nodes["/b/extra.txt"]; exists {
		t.Fatal("expected unrelated /b/extra.txt to be deleted")
	}

	// Case 2: same-side case collision (A/Foo.txt and A/foo.txt) targeting B.
	fsA2 := newSyncMemFS()
	fsA2.addFile("/a/Foo.txt", "upper", t0)
	fsA2.addFile("/a/foo.txt", "lower", t0)
	fsB2 := newSyncMemFS()
	fsB2.addDir("/b")
	res2, err := CompareDirectories(context.Background(),
		SyncSide{Root: "/a", OpenRemote: fsA2.open},
		SyncSide{Root: "/b", OpenRemote: fsB2.open},
		CompareOptions{},
	)
	if err != nil {
		t.Fatalf("CompareDirectories same-side: %v", err)
	}
	for _, item := range BuildSyncPlan(res2, SyncAToB, true) {
		if item.Action != SyncActionNone || item.Selected {
			t.Fatalf("same-side case collision %+v must be non-actionable", item)
		}
	}

	// Case 3: skipped symlink A/Docs must protect case-aliased B/docs/old in both directions.
	fsA3 := newSyncMemFS()
	fsA3.addSymlink("/a/Docs")
	fsB3 := newSyncMemFS()
	fsB3.addFile("/b/docs/old", "keep-me", t0)
	res3, err := CompareDirectories(context.Background(),
		SyncSide{Root: "/a", OpenRemote: fsA3.open},
		SyncSide{Root: "/b", OpenRemote: fsB3.open},
		CompareOptions{},
	)
	if err != nil {
		t.Fatalf("CompareDirectories symlink case alias: %v", err)
	}
	if !res3.PathProtectedBySkip("docs/old") {
		t.Fatalf("expected case-aliased symlink A/Docs to protect docs/old (SkippedPathsA=%v)", res3.SkippedPathsA)
	}
	for _, dir := range []SyncDirection{SyncAToB, SyncBToA} {
		for _, item := range BuildSyncPlan(res3, dir, true) {
			if item.Action != SyncActionNone || item.Selected {
				t.Fatalf("dir=%v must protect case-aliased symlink descendant %+v", dir, item)
			}
		}
	}
}

func TestDirSyncSkipsDeletePhaseWhenCopyFails(t *testing.T) {
	t0 := time.Unix(1700009500, 0)

	fsA := newSyncMemFS()
	fsA.addFile("/a/ok.txt", "ok", t0)
	fsA.addFile("/a/broken.txt", "dropped", t0)
	fsA.failOpen["/a/broken.txt"] = errors.New("connection reset by peer")

	fsB := newSyncMemFS()
	fsB.addFile("/b/old.txt", "must-survive-copy-failure", t0)

	sideA := SyncSide{Root: "/a", OpenRemote: fsA.open}
	sideB := SyncSide{Root: "/b", OpenRemote: fsB.open}
	res, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := BuildSyncPlan(res, SyncAToB, true)
	events := map[string]SyncItemEvent{}
	sum := ExecuteSync(context.Background(), sideA, sideB, plan, func(ev SyncItemEvent) {
		events[ev.RelPath] = ev
	})
	if sum.Succeeded != 1 || sum.Failed != 2 {
		t.Fatalf("summary = %+v, want 1 succeeded (ok.txt), 2 failed (broken.txt + skipped old.txt)", sum)
	}
	if events["old.txt"].State != SyncItemFailed || !strings.Contains(events["old.txt"].Err, "skipped deletion") {
		t.Fatalf("old.txt event = %+v, want skipped deletion failure", events["old.txt"])
	}
	if got := fsB.nodes["/b/old.txt"]; got == nil || string(got.data) != "must-survive-copy-failure" {
		t.Fatalf("/b/old.txt was deleted despite copy failure: %+v", got)
	}
}

func TestDirSyncSymlinkedOverlappingRootsRejectedAndSourceSurvives(t *testing.T) {
	t0 := time.Unix(1700010000, 0)

	// Case 1: Real local filesystem with alias -> data symlink.
	// Comparing A = alias/src against B = data must be rejected, and executing a
	// forced destructive plan must also refuse so data/src/a.txt survives intact.
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	srcDir := filepath.Join(dataDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(srcDir, "a.txt")
	if err := os.WriteFile(srcFile, []byte("precious-source-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	aliasDir := filepath.Join(base, "alias")
	if err := os.Symlink(dataDir, aliasDir); err == nil {
		sideA := SyncSide{Root: filepath.Join(aliasDir, "src"), Local: true}
		sideB := SyncSide{Root: dataDir, Local: true}

		if !LocalPathsOverlapPhysically(sideA.Root, sideB.Root) {
			t.Fatalf("LocalPathsOverlapPhysically(%q, %q) = false, want true", sideA.Root, sideB.Root)
		}
		if _, err := CompareDirectories(context.Background(), sideA, sideB, CompareOptions{}); !errors.Is(err, ErrSyncRootsOverlap) {
			t.Fatalf("CompareDirectories(alias/src, data) err = %v, want ErrSyncRootsOverlap", err)
		}

		// Even if a destructive plan was constructed before the symlink existed,
		// ExecuteSync must re-check physical ancestry and protect data/src/a.txt.
		st, err := os.Lstat(srcFile)
		if err != nil {
			t.Fatal(err)
		}
		forcedPlan := []SyncPlanItem{
			{RelPath: "a.txt", Action: SyncActionCopy, Selected: true, Source: &SyncEntry{RelPath: "a.txt", Size: st.Size(), ModTime: st.ModTime()}},
			{RelPath: "src/a.txt", Action: SyncActionDelete, Selected: true, Dest: &SyncEntry{RelPath: "src/a.txt", Size: st.Size(), ModTime: st.ModTime()}},
			{RelPath: "src", IsDir: true, Action: SyncActionDelete, Selected: true, Dest: &SyncEntry{RelPath: "src", IsDir: true}},
		}
		var failedErrs []string
		sum := ExecuteSync(context.Background(), sideA, sideB, forcedPlan, func(ev SyncItemEvent) {
			if ev.State == SyncItemFailed {
				failedErrs = append(failedErrs, ev.Err)
			}
		})
		if sum.Succeeded != 0 || sum.Failed != len(forcedPlan) {
			t.Fatalf("ExecuteSync overlapping local roots summary = %+v, want 0 succeeded, %d failed", sum, len(forcedPlan))
		}
		if len(failedErrs) == 0 || !strings.Contains(failedErrs[0], ErrSyncRootsOverlap.Error()) {
			t.Fatalf("expected ErrSyncRootsOverlap, got %v", failedErrs)
		}
		if got, err := os.ReadFile(srcFile); err != nil || string(got) != "precious-source-data" {
			t.Fatalf("original source data/src/a.txt was lost: %q (%v)", got, err)
		}
	}

	// Case 2: Same-server remote SFTP with /alias -> /data symlink.
	srv := newSyncMemFS()
	srv.addFile("/data/src/a.txt", "remote-source-data", t0)
	srv.addSymlinkTo("/alias", "/data")

	remA := SyncSide{Root: "/alias/src", OpenRemote: srv.open}
	remB := SyncSide{Root: "/data", OpenRemote: srv.open}
	if _, err := CompareDirectories(context.Background(), remA, remB, CompareOptions{}); !errors.Is(err, ErrSyncRootsOverlap) {
		t.Fatalf("remote CompareDirectories(/alias/src, /data) err = %v, want ErrSyncRootsOverlap", err)
	}
	forcedRemote := []SyncPlanItem{
		{RelPath: "src/a.txt", Action: SyncActionDelete, Selected: true, Dest: &SyncEntry{RelPath: "src/a.txt", Size: int64(len("remote-source-data")), ModTime: t0}},
	}
	sumRem := ExecuteSync(context.Background(), remA, remB, forcedRemote, nil)
	if sumRem.Succeeded != 0 || sumRem.Failed != 1 {
		t.Fatalf("remote overlapping ExecuteSync summary = %+v, want 0 succeeded, 1 failed", sumRem)
	}
	if got := srv.nodes["/data/src/a.txt"]; got == nil || string(got.data) != "remote-source-data" {
		t.Fatalf("remote /data/src/a.txt was lost: %+v", got)
	}

	// Case 3: When root identity cannot be established (RealPath unsupported on
	// same server, or unknown remote host identity), destructive sync is disabled.
	unverifiedSame := newSyncMemFS()
	unverifiedSame.noRealPath = true
	unverifiedSame.addFile("/dirA/keep.txt", "same", t0)
	unverifiedSame.addFile("/dirB/keep.txt", "same", t0)
	unverifiedSame.addFile("/dirB/extra.txt", "must-not-delete", t0)

	sideUA := SyncSide{Root: "/dirA", OpenRemote: unverifiedSame.open}
	sideUB := SyncSide{Root: "/dirB", OpenRemote: unverifiedSame.open}
	resU, err := CompareDirectories(context.Background(), sideUA, sideUB, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories unverified same server: %v", err)
	}
	if resU.RootIdentityVerified || !resU.DestructiveBlocked(SyncAToB) {
		t.Fatalf("expected RootIdentityVerified=false & DestructiveBlocked=true when RealPath fails: %+v", resU)
	}
	for _, item := range BuildSyncPlan(resU, SyncAToB, true) {
		if item.Action == SyncActionDelete || item.Selected {
			t.Fatalf("unverified root identity scheduled deletion: %+v", item)
		}
	}
	forcedDel := []SyncPlanItem{
		{RelPath: "extra.txt", Action: SyncActionDelete, Selected: true, Dest: &SyncEntry{RelPath: "extra.txt", Size: int64(len("must-not-delete")), ModTime: t0}},
	}
	var unverifiedErr string
	sumU := ExecuteSync(context.Background(), sideUA, sideUB, forcedDel, func(ev SyncItemEvent) {
		unverifiedErr = ev.Err
	})
	if sumU.Succeeded != 0 || sumU.Failed != 1 {
		t.Fatalf("unverified ExecuteSync summary = %+v, want 0 succeeded, 1 failed", sumU)
	}
	if !strings.Contains(unverifiedErr, ErrSyncRootIdentityUnverified.Error()) {
		t.Fatalf("expected ErrSyncRootIdentityUnverified, got %q", unverifiedErr)
	}
	if got := unverifiedSame.nodes["/dirB/extra.txt"]; got == nil || string(got.data) != "must-not-delete" {
		t.Fatalf("extra.txt deleted despite unverified root identity: %+v", got)
	}

	// Case 4: Unknown remote host identity (no EndpointIdentity and empty HostID).
	unkA := newSyncMemFS()
	unkA.noEndpointID = true
	unkA.addDir("/a")
	unkB := newSyncMemFS()
	unkB.noEndpointID = true
	unkB.addFile("/b/extra.txt", "keep-unknown-host", t0)
	resUnk, err := CompareDirectories(context.Background(),
		SyncSide{Root: "/a", OpenRemote: unkA.open},
		SyncSide{Root: "/b", OpenRemote: unkB.open},
		CompareOptions{},
	)
	if err != nil {
		t.Fatalf("CompareDirectories unknown host: %v", err)
	}
	if resUnk.RootIdentityVerified || !resUnk.DestructiveBlocked(SyncAToB) {
		t.Fatalf("expected DestructiveBlocked=true when remote host identity is unknown: %+v", resUnk)
	}
	for _, item := range BuildSyncPlan(resUnk, SyncAToB, true) {
		if item.Action == SyncActionDelete {
			t.Fatalf("unknown remote host identity scheduled deletion: %+v", item)
		}
	}
}

func TestDirSyncMixedLocalAndSFTPDisablesDestructiveActions(t *testing.T) {
	t0 := time.Unix(1700012000, 0)

	// Mixed Local <-> SFTP pair: an SFTP endpoint can expose the same underlying
	// storage as the local folder (e.g. localhost SSH, bind mount, or network share),
	// so physical disjointness cannot be established. Comparison must still work,
	// non-destructive copies must still work, and all deletions and type
	// replacements must be disabled in both BuildSyncPlan and ExecuteSync.
	localRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(localRoot, "from_local.txt"), []byte("local-new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "file_vs_dir"), []byte("local-file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(localRoot, "dir_vs_file"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "dir_vs_file", "child.txt"), []byte("local-child"), 0o644); err != nil {
		t.Fatal(err)
	}

	remFS := newSyncMemFS()
	remFS.addFile("/data/src/a.txt", "potentially-same-storage-source", t0)
	remFS.addFile("/data/from_remote.txt", "remote-new", t0)
	remFS.addFile("/data/file_vs_dir/old.txt", "remote-dir-content", t0)
	remFS.addFile("/data/dir_vs_file", "remote-file", t0)

	localSide := SyncSide{Root: localRoot, Local: true}
	remoteSide := SyncSide{Root: "/data", OpenRemote: remFS.open}

	res, err := CompareDirectories(context.Background(), localSide, remoteSide, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories mixed local/SFTP failed: %v", err)
	}
	if res.RootIdentityVerified {
		t.Fatal("expected RootIdentityVerified=false for mixed local/SFTP pair")
	}
	if !res.DestructiveBlocked(SyncAToB) || !res.DestructiveBlocked(SyncBToA) {
		t.Fatalf("expected DestructiveBlocked=true in both directions, got A->B=%v B->A=%v",
			res.DestructiveBlocked(SyncAToB), res.DestructiveBlocked(SyncBToA))
	}

	// BuildSyncPlan with deleteExtra=true must block all deletions and type
	// replacements in BOTH directions while keeping non-destructive Copy actionable.
	for _, dir := range []SyncDirection{SyncAToB, SyncBToA} {
		plan := BuildSyncPlan(res, dir, true)
		var sawCopy bool
		for _, item := range plan {
			if item.Action == SyncActionDelete {
				t.Fatalf("dir=%v: mixed local/SFTP scheduled deletion: %+v", dir, item)
			}
			if item.TypeMismatch && (item.Action != SyncActionNone || item.Selected) {
				t.Fatalf("dir=%v: mixed local/SFTP scheduled destructive type replacement: %+v", dir, item)
			}
			if item.Action == SyncActionCopy && item.Selected {
				sawCopy = true
			}
		}
		if !sawCopy {
			t.Fatalf("dir=%v: expected non-destructive Copy items to remain actionable in plan %+v", dir, plan)
		}
	}

	// Direct ExecuteSync gate: forced deletions and type replacements (both
	// File->Dir and Dir->File, including without explicit TypeMismatch flag)
	// must be refused with ErrSyncRootIdentityUnverified in Local->SFTP.
	forcedLocalToRemote := []SyncPlanItem{
		{
			RelPath:  "src/a.txt",
			Action:   SyncActionDelete,
			Selected: true,
			Dest:     &SyncEntry{RelPath: "src/a.txt", Size: int64(len("potentially-same-storage-source")), ModTime: t0},
		},
		{
			RelPath:      "dir_vs_file",
			IsDir:        true,
			Action:       SyncActionUpdate,
			TypeMismatch: true,
			Selected:     true,
			Source:       &SyncEntry{RelPath: "dir_vs_file", IsDir: true},
			Dest:         &SyncEntry{RelPath: "dir_vs_file", Size: int64(len("remote-file")), ModTime: t0},
		},
		{
			RelPath:  "file_vs_dir",
			IsDir:    false,
			Action:   SyncActionUpdate,
			Selected: true, // intentionally omit TypeMismatch to verify Dest.IsDir != IsDir normalization
			Source:   &SyncEntry{RelPath: "file_vs_dir", Size: int64(len("local-file"))},
			Dest:     &SyncEntry{RelPath: "file_vs_dir", IsDir: true},
		},
	}
	var l2rErrs []string
	sumL2R := ExecuteSync(context.Background(), localSide, remoteSide, forcedLocalToRemote, func(ev SyncItemEvent) {
		if ev.State == SyncItemFailed {
			l2rErrs = append(l2rErrs, ev.Err)
		}
	})
	if sumL2R.Succeeded != 0 || sumL2R.Failed != len(forcedLocalToRemote) {
		t.Fatalf("forced Local->SFTP destructive summary = %+v, want 0 succeeded, %d failed", sumL2R, len(forcedLocalToRemote))
	}
	for _, msg := range l2rErrs {
		if !strings.Contains(msg, ErrSyncRootIdentityUnverified.Error()) {
			t.Fatalf("expected ErrSyncRootIdentityUnverified, got %q", msg)
		}
	}
	if got := remFS.nodes["/data/src/a.txt"]; got == nil || string(got.data) != "potentially-same-storage-source" {
		t.Fatalf("remote /data/src/a.txt was damaged: %+v", got)
	}
	if got := remFS.nodes["/data/file_vs_dir/old.txt"]; got == nil || string(got.data) != "remote-dir-content" {
		t.Fatalf("remote /data/file_vs_dir/old.txt was damaged: %+v", got)
	}
	if got := remFS.nodes["/data/dir_vs_file"]; got == nil || got.isDir || string(got.data) != "remote-file" {
		t.Fatalf("remote /data/dir_vs_file was damaged: %+v", got)
	}

	// Same execution gate check in reverse direction (SFTP -> Local).
	forcedRemoteToLocal := []SyncPlanItem{
		{
			RelPath:  "from_local.txt",
			Action:   SyncActionDelete,
			Selected: true,
			Dest:     &SyncEntry{RelPath: "from_local.txt", Size: int64(len("local-new"))},
		},
		{
			RelPath:      "file_vs_dir",
			IsDir:        true,
			Action:       SyncActionUpdate,
			TypeMismatch: true,
			Selected:     true,
			Source:       &SyncEntry{RelPath: "file_vs_dir", IsDir: true},
			Dest:         &SyncEntry{RelPath: "file_vs_dir", Size: int64(len("local-file"))},
		},
		{
			RelPath:      "dir_vs_file",
			IsDir:        false,
			Action:       SyncActionUpdate,
			TypeMismatch: true,
			Selected:     true,
			Source:       &SyncEntry{RelPath: "dir_vs_file", Size: int64(len("remote-file")), ModTime: t0},
			Dest:         &SyncEntry{RelPath: "dir_vs_file", IsDir: true},
		},
	}
	sumR2L := ExecuteSync(context.Background(), remoteSide, localSide, forcedRemoteToLocal, nil)
	if sumR2L.Succeeded != 0 || sumR2L.Failed != len(forcedRemoteToLocal) {
		t.Fatalf("forced SFTP->Local destructive summary = %+v, want 0 succeeded, %d failed", sumR2L, len(forcedRemoteToLocal))
	}
	if got, err := os.ReadFile(filepath.Join(localRoot, "from_local.txt")); err != nil || string(got) != "local-new" {
		t.Fatalf("local from_local.txt was damaged: %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(localRoot, "file_vs_dir")); err != nil || string(got) != "local-file" {
		t.Fatalf("local file_vs_dir was damaged: %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(localRoot, "dir_vs_file", "child.txt")); err != nil || string(got) != "local-child" {
		t.Fatalf("local dir_vs_file/child.txt was damaged: %q (%v)", got, err)
	}

	// Non-destructive copy from the safe BuildSyncPlan still works on mixed local/SFTP.
	safePlan := BuildSyncPlan(res, SyncAToB, true)
	safeSum := ExecuteSync(context.Background(), localSide, remoteSide, safePlan, nil)
	if safeSum.Failed != 0 || safeSum.Succeeded == 0 {
		t.Fatalf("safe mixed Local->SFTP copy summary = %+v, want >=1 succeeded, 0 failed", safeSum)
	}
	if got := remFS.nodes["/data/from_local.txt"]; got == nil || string(got.data) != "local-new" {
		t.Fatalf("expected non-destructive copy of from_local.txt to succeed, got %+v", got)
	}
	if got := remFS.nodes["/data/src/a.txt"]; got == nil || string(got.data) != "potentially-same-storage-source" {
		t.Fatalf("remote extra /data/src/a.txt should remain untouched, got %+v", got)
	}
}
