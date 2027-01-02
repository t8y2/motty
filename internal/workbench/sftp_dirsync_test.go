package workbench

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// dirSyncFakeFS is a thread-safe in-memory SFTP server used by workbench
// dual-pane Compare & Sync tests.
type dirSyncFakeFS struct {
	mu           sync.Mutex
	nodes        map[string]*dirSyncFakeNode
	failWrite    map[string]error
	failRemove   map[string]error
	noRealPath   bool
	noEndpointID bool
}

type dirSyncFakeNode struct {
	name    string
	isDir   bool
	mode    os.FileMode
	modTime time.Time
	data    []byte
}

type dirSyncFakeInfo struct{ node dirSyncFakeNode }

func (i dirSyncFakeInfo) Name() string       { return i.node.name }
func (i dirSyncFakeInfo) Size() int64        { return int64(len(i.node.data)) }
func (i dirSyncFakeInfo) Mode() os.FileMode  { return i.node.mode }
func (i dirSyncFakeInfo) ModTime() time.Time { return i.node.modTime }
func (i dirSyncFakeInfo) IsDir() bool        { return i.node.isDir }
func (i dirSyncFakeInfo) Sys() any           { return nil }

func newDirSyncFakeFS() *dirSyncFakeFS {
	return &dirSyncFakeFS{
		nodes: map[string]*dirSyncFakeNode{
			"/": {name: "/", isDir: true, mode: os.ModeDir | 0o755, modTime: time.Unix(1700000000, 0)},
		},
		failWrite:  map[string]error{},
		failRemove: map[string]error{},
	}
}

func (fs *dirSyncFakeFS) mkdirAll(p string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	p = path.Clean(p)
	cur := ""
	for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		if _, ok := fs.nodes[cur]; !ok {
			fs.nodes[cur] = &dirSyncFakeNode{name: seg, isDir: true, mode: os.ModeDir | 0o755, modTime: time.Unix(1700000000, 0)}
		}
	}
}

func (fs *dirSyncFakeFS) putFile(p, body string, mtime time.Time) {
	fs.mkdirAll(path.Dir(p))
	fs.mu.Lock()
	defer fs.mu.Unlock()
	p = path.Clean(p)
	fs.nodes[p] = &dirSyncFakeNode{name: path.Base(p), mode: 0o644, modTime: mtime, data: []byte(body)}
}

func (fs *dirSyncFakeFS) open() (sftpclient.Remote, error) {
	return &dirSyncFakeRemote{fs: fs}, nil
}

type dirSyncFakeRemote struct{ fs *dirSyncFakeFS }

func (r *dirSyncFakeRemote) Getwd() (string, error) { return "/", nil }
func (r *dirSyncFakeRemote) Close() error           { return nil }

func (r *dirSyncFakeRemote) EndpointIdentity() string {
	if r.fs.noEndpointID {
		return ""
	}
	return fmt.Sprintf("fakefs:%p", r.fs)
}

func (r *dirSyncFakeRemote) RealPath(p string) (string, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	if r.fs.noRealPath {
		return "", errors.New("realpath unsupported")
	}
	p = path.Clean(p)
	if _, ok := r.fs.nodes[p]; !ok {
		return "", os.ErrNotExist
	}
	return p, nil
}

func (r *dirSyncFakeRemote) ReadDir(dir string) ([]os.FileInfo, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	dir = path.Clean(dir)
	node, ok := r.fs.nodes[dir]
	if !ok {
		return nil, os.ErrNotExist
	}
	if !node.isDir {
		return nil, errors.New("not a directory")
	}
	var out []os.FileInfo
	for p, child := range r.fs.nodes {
		if p != "/" && path.Dir(p) == dir {
			out = append(out, dirSyncFakeInfo{node: *child})
		}
	}
	return out, nil
}

func (r *dirSyncFakeRemote) Open(p string) (io.ReadCloser, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	node, ok := r.fs.nodes[path.Clean(p)]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(slices.Clone(node.data))), nil
}

func (r *dirSyncFakeRemote) Lstat(p string) (os.FileInfo, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	node, ok := r.fs.nodes[path.Clean(p)]
	if !ok {
		return nil, os.ErrNotExist
	}
	return dirSyncFakeInfo{node: *node}, nil
}

func (r *dirSyncFakeRemote) Mkdir(p string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if _, exists := r.fs.nodes[p]; exists {
		return os.ErrExist
	}
	if _, ok := r.fs.nodes[path.Dir(p)]; !ok {
		return os.ErrNotExist
	}
	r.fs.nodes[p] = &dirSyncFakeNode{name: path.Base(p), isDir: true, mode: os.ModeDir | 0o755, modTime: time.Now()}
	return nil
}

func (r *dirSyncFakeRemote) Chmod(p string, mode os.FileMode) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	if node, ok := r.fs.nodes[path.Clean(p)]; ok {
		node.mode = (node.mode &^ os.ModePerm) | mode.Perm()
		return nil
	}
	return os.ErrNotExist
}

func (r *dirSyncFakeRemote) Chtimes(p string, _, mtime time.Time) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	if node, ok := r.fs.nodes[path.Clean(p)]; ok {
		node.modTime = mtime
		return nil
	}
	return os.ErrNotExist
}

func (r *dirSyncFakeRemote) Rename(oldPath, newPath string) error {
	return r.PosixRename(oldPath, newPath)
}

func (r *dirSyncFakeRemote) PosixRename(oldPath, newPath string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	oldPath, newPath = path.Clean(oldPath), path.Clean(newPath)
	if err := r.fs.failWrite[newPath]; err != nil {
		return err
	}
	node, ok := r.fs.nodes[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	delete(r.fs.nodes, oldPath)
	node.name = path.Base(newPath)
	r.fs.nodes[newPath] = node
	return nil
}

func (r *dirSyncFakeRemote) Remove(p string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if err := r.fs.failRemove[p]; err != nil {
		return err
	}
	delete(r.fs.nodes, p)
	return nil
}

func (r *dirSyncFakeRemote) RemoveDirectory(p string) error {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if err := r.fs.failRemove[p]; err != nil {
		return err
	}
	for other := range r.fs.nodes {
		if other != p && path.Dir(other) == p {
			return errors.New("directory not empty")
		}
	}
	delete(r.fs.nodes, p)
	return nil
}

type dirSyncFakeFile struct {
	fs   *dirSyncFakeFS
	path string
	buf  bytes.Buffer
	rd   *bytes.Reader
	wr   bool
}

func (f *dirSyncFakeFile) Read(p []byte) (int, error) {
	if f.rd == nil {
		return 0, io.EOF
	}
	return f.rd.Read(p)
}
func (f *dirSyncFakeFile) Write(p []byte) (int, error) { return f.buf.Write(p) }
func (f *dirSyncFakeFile) Seek(off int64, whence int) (int64, error) {
	if f.rd != nil {
		return f.rd.Seek(off, whence)
	}
	return int64(f.buf.Len()), nil
}
func (f *dirSyncFakeFile) Stat() (os.FileInfo, error) {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	if node, ok := f.fs.nodes[f.path]; ok {
		return dirSyncFakeInfo{node: *node}, nil
	}
	return nil, os.ErrNotExist
}
func (f *dirSyncFakeFile) Sync() error          { return nil }
func (f *dirSyncFakeFile) Truncate(int64) error { return nil }
func (f *dirSyncFakeFile) Close() error {
	if !f.wr {
		return nil
	}
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	if node, ok := f.fs.nodes[f.path]; ok {
		node.data = slices.Clone(f.buf.Bytes())
	}
	return nil
}

func (r *dirSyncFakeRemote) OpenTransferFile(p string, flags int) (sftpclient.TransferFile, error) {
	r.fs.mu.Lock()
	defer r.fs.mu.Unlock()
	p = path.Clean(p)
	if flags&(os.O_WRONLY|os.O_RDWR|os.O_CREATE) != 0 {
		if _, ok := r.fs.nodes[path.Dir(p)]; !ok {
			return nil, os.ErrNotExist
		}
		r.fs.nodes[p] = &dirSyncFakeNode{name: path.Base(p), mode: 0o644, modTime: time.Now()}
		return &dirSyncFakeFile{fs: r.fs, path: p, wr: true}, nil
	}
	node, ok := r.fs.nodes[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &dirSyncFakeFile{fs: r.fs, path: p, rd: bytes.NewReader(slices.Clone(node.data))}, nil
}

func newTwoRemoteSFTPWorkspace(t *testing.T, fsA, fsB *dirSyncFakeFS, dirA, dirB string) (*State, *sftpWindow, *sftpPaneTab, *sftpPaneTab) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	w := state.ensureSFTPWorkspace()
	state.sftpWorkspaceInitialized = true

	makeRemoteTab := func(side int, id uint32, title, addr, dir string, fs *dirSyncFakeFS) *sftpPaneTab {
		conn := &fakeConn{
			status: sshconn.Status{Phase: sshconn.PhaseConnected},
		}
		session := Session{
			ID:      id,
			HostID:  id,
			Title:   title,
			Address: addr,
			host:    Host{ID: id, Label: title, Address: addr, Port: 22, User: "ops", Protocol: protocolSSH},
			conn:    conn,
			phase:   sshconn.PhaseConnected,
		}
		tab := w.newRemotePaneTab(side, session, false, id, dir)
		tab.boundConn = conn
		tab.view.openFiles = fs.open
		tab.view.worker = sftpclient.NewWorker(fs.open, func() {})
		t.Cleanup(tab.view.worker.Close)
		tab.view.busy = false
		tab.view.path = dir
		tab.view.sftpFolder.path = dir
		pane := &w.panes[side]
		pane.tabs = append(pane.tabs, tab)
		pane.activeTabID = tab.id
		pane.mode = sftpPaneTabs
		return tab
	}

	tabA := makeRemoteTab(0, 101, "Server A", "10.0.0.1:22", dirA, fsA)
	tabB := makeRemoteTab(1, 102, "Server B", "10.0.0.2:22", dirB, fsB)
	state.activeSection = sectionSFTP
	return state, w, tabA, tabB
}

func TestSFTPDirSyncTwoRemoteServersWorkflow(t *testing.T) {
	t0 := time.Unix(1700005000, 0)
	tNew := t0.Add(90 * time.Second)

	fsA := newDirSyncFakeFS()
	fsA.putFile("/srv/a/same.txt", "same", t0)
	fsA.putFile("/srv/a/new.txt", "fresh-from-a", tNew)
	fsA.putFile("/srv/a/changed.txt", "updated-body", tNew)
	fsA.putFile("/srv/a/flaky.txt", "retry-me", tNew)
	fsA.putFile("/srv/a/.git/config", "ignored-git", t0)

	fsB := newDirSyncFakeFS()
	fsB.putFile("/srv/b/same.txt", "same", t0)
	fsB.putFile("/srv/b/changed.txt", "old", t0)
	fsB.putFile("/srv/b/extra.txt", "extra-on-b", t0)
	fsB.putFile("/srv/b/.svn/entries", "ignored-svn", t0)
	fsB.failWrite["/srv/b/flaky.txt"] = errors.New("permission denied")

	state, w, _, _ := newTwoRemoteSFTPWorkspace(t, fsA, fsB, "/srv/a", "/srv/b")
	if !w.canOpenDirSync() {
		t.Fatal("expected canOpenDirSync() = true for two ready SFTP servers")
	}

	// Open the Compare & Sync modal via the toolbar hit ID.
	w.click(hitSFTPDirSync)
	if !w.dirSync.open {
		t.Fatal("expected dirSync dialog to open")
	}
	if w.dirSync.deleteExtra {
		t.Fatal("deleteExtra must be disabled by default")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})

	counts := w.dirSync.counts()
	if counts.newCount != 2 || counts.changedCount != 1 || counts.missingCount != 1 {
		t.Fatalf("unexpected diff counts: %+v (plan=%+v)", counts, w.dirSync.plan)
	}
	// Missing item must NOT be marked for deletion while deleteExtra is off.
	extraIdx := w.dirSync.indexByRel["extra.txt"]
	if got := w.dirSync.plan[extraIdx]; got.Action != sftpclient.SyncActionNone || got.Selected {
		t.Fatalf("extra.txt with deleteExtra=false: %+v", got)
	}

	// Flip direction to B -> A and back to A -> B without re-scanning.
	w.click(hitSFTPDirSyncDirBA)
	if w.dirSync.direction != sftpclient.SyncBToA {
		t.Fatal("expected SyncBToA after clicking B -> A")
	}
	if got := w.dirSync.plan[w.dirSync.indexByRel["extra.txt"]]; got.Status != sftpclient.DiffNew || got.Action != sftpclient.SyncActionCopy {
		t.Fatalf("B->A extra.txt = %+v, want DiffNew/Copy", got)
	}
	w.click(hitSFTPDirSyncDirAB)

	// Filter pills and individual selection toggling.
	w.click(hitSFTPDirSyncFilterNew)
	if len(w.dirSync.visible) != 2 {
		t.Fatalf("New filter visible = %d, want 2", len(w.dirSync.visible))
	}
	w.click(hitSFTPDirSyncFilterAll)
	if len(w.dirSync.visible) != 4 {
		t.Fatalf("All filter visible = %d, want 4", len(w.dirSync.visible))
	}

	// Uncheck new.txt so only changed.txt and flaky.txt are synced.
	newIdx := w.dirSync.indexByRel["new.txt"]
	w.click(hitSFTPDirSyncRowChecks.At(newIdx))
	if w.dirSync.plan[newIdx].Selected {
		t.Fatal("expected new.txt to be deselected after clicking its checkbox")
	}

	// Paint the dialog to verify layout & drawing do not panic.
	canvas := &gfx.Canvas{}
	w.paint(canvas, gfx.Size{Width: 1200, Height: 800})

	// Run relayed sync: changed.txt should succeed, flaky.txt should fail,
	// new.txt (unchecked) and extra.txt (delete disabled) must remain untouched.
	w.click(hitSFTPDirSyncStart)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.syncing && w.dirSync.syncFinished
	})
	if w.dirSync.syncDone != 1 || w.dirSync.syncFailed != 1 {
		t.Fatalf("after first sync: done=%d failed=%d, want done=1 failed=1", w.dirSync.syncDone, w.dirSync.syncFailed)
	}
	if _, exists := fsB.nodes["/srv/b/new.txt"]; exists {
		t.Fatal("unselected new.txt should not have been copied")
	}
	if _, exists := fsB.nodes["/srv/b/extra.txt"]; !exists {
		t.Fatal("extra.txt should not have been deleted when deleteExtra is off")
	}
	if got := fsB.nodes["/srv/b/changed.txt"]; got == nil || string(got.data) != "updated-body" {
		t.Fatalf("changed.txt on B = %+v, want updated-body", got)
	}

	// Retry failed transfer after clearing the error on Server B.
	fsB.mu.Lock()
	delete(fsB.failWrite, "/srv/b/flaky.txt")
	fsB.mu.Unlock()
	w.click(hitSFTPDirSyncRetry)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.syncing && w.dirSync.syncFinished
	})
	if w.dirSync.syncFailed != 0 || w.dirSync.syncDone != 1 {
		t.Fatalf("after retry: done=%d failed=%d, want done=1 failed=0", w.dirSync.syncDone, w.dirSync.syncFailed)
	}
	if got := fsB.nodes["/srv/b/flaky.txt"]; got == nil || string(got.data) != "retry-me" {
		t.Fatalf("flaky.txt on B = %+v, want retry-me", got)
	}

	// After writes, inventory is stale: enabling deleteExtra or starting a new
	// sync without re-comparing must be blocked until a fresh compare completes.
	if !w.dirSync.inventoryStale {
		t.Fatal("expected inventoryStale=true after writes")
	}
	w.click(hitSFTPDirSyncDeleteExtra)
	if w.dirSync.deleteExtra {
		t.Fatal("deleteExtra must stay disabled while inventory is stale")
	}

	// Re-compare fresh, then enable deleteExtra, select extra.txt only, and delete it.
	w.click(hitSFTPDirSyncCompare)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})
	if w.dirSync.inventoryStale {
		t.Fatal("expected inventoryStale=false after fresh compare")
	}
	w.click(hitSFTPDirSyncSelectNone)
	w.click(hitSFTPDirSyncDeleteExtra)
	if !w.dirSync.deleteExtra {
		t.Fatal("expected deleteExtra=true after toggling checkbox on fresh inventory")
	}
	extraIdx = w.dirSync.indexByRel["extra.txt"]
	if got := w.dirSync.plan[extraIdx]; got.Action != sftpclient.SyncActionDelete || !got.Selected {
		t.Fatalf("extra.txt with deleteExtra=true: %+v", got)
	}
	w.click(hitSFTPDirSyncStart)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.syncing && w.dirSync.syncFinished
	})
	if _, exists := fsB.nodes["/srv/b/extra.txt"]; exists {
		t.Fatal("expected extra.txt to be deleted after enabling deleteExtra")
	}

	// Paint again in completed state and close via Escape.
	w.paint(&gfx.Canvas{}, gfx.Size{Width: 1200, Height: 800})
	w.key(gfx.KeyEvent{Key: gfx.KeyEscape})
	if w.dirSync.open {
		t.Fatal("expected Escape to close dirSync dialog")
	}
}

func TestSFTPDirSyncDirectScriptAndFallbackToRelay(t *testing.T) {
	script := buildDirectSyncScript("/srv/src", "/srv/dst", "ops@10.0.0.2", 2222, "/tmp/.kh", "/tmp/.files")
	for _, want := range []string{
		"ConnectTimeout=10",
		"StrictHostKeyChecking=yes",
		"--no-inplace",
		`--files-from="$motty_files" --from0`,
		"motty-direct-unsupported",
		"motty-direct-started",
		`'/srv/src/'`,
		`'ops@10.0.0.2:/srv/dst/'`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("buildDirectSyncScript missing %q:\n%s", want, script)
		}
	}

	t0 := time.Unix(1700006000, 0)
	fsA := newDirSyncFakeFS()
	fsA.putFile("/a/app.bin", "binary-payload", t0)
	fsB := newDirSyncFakeFS()
	fsB.putFile("/b/stale.txt", "remove-me", t0)

	sideA := sftpclient.SyncSide{Root: "/a", OpenRemote: fsA.open}
	sideB := sftpclient.SyncSide{Root: "/b", OpenRemote: fsB.open}
	res, err := sftpclient.CompareDirectories(context.Background(), sideA, sideB, sftpclient.CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := sftpclient.BuildSyncPlan(res, sftpclient.SyncAToB, true)

	// Simulate servers that cannot reach each other: direct runner returns
	// ErrDirectUnsupported and must fall back cleanly to memory relay.
	failingDirect := func(context.Context, []sftpclient.SyncPlanItem, func(int64, int64)) error {
		return sftpclient.ErrDirectUnsupported
	}
	summary, fellBack := runDirectThenRelaySync(context.Background(), failingDirect, sideA, sideB, plan, func(sftpclient.SyncItemEvent) {})
	if !fellBack {
		t.Fatal("expected fallback to relay when direct server-to-server transfer is unavailable")
	}
	if summary.Failed != 0 || summary.Succeeded != 2 {
		t.Fatalf("fallback summary = %+v, want 2 succeeded, 0 failed", summary)
	}
	if got := fsB.nodes["/b/app.bin"]; got == nil || string(got.data) != "binary-payload" {
		t.Fatalf("app.bin on B after fallback = %+v", got)
	}
	if _, exists := fsB.nodes["/b/stale.txt"]; exists {
		t.Fatal("stale.txt should have been deleted during fallback sync")
	}
}

func TestSFTPDirSyncClosingTabClosesDialog(t *testing.T) {
	fsA := newDirSyncFakeFS()
	fsA.mkdirAll("/srv/a")
	fsB := newDirSyncFakeFS()
	fsB.mkdirAll("/srv/b")
	state, w, tabA, _ := newTwoRemoteSFTPWorkspace(t, fsA, fsB, "/srv/a", "/srv/b")

	w.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})
	if !w.dirSync.open {
		t.Fatal("expected dirSync dialog open")
	}
	w.removePaneTab(tabA, false)
	if w.dirSync.open {
		t.Fatal("expected closing participating tab to close dirSync dialog")
	}
}

func TestSFTPDirSyncReverseDirectionAfterWritesRecompares(t *testing.T) {
	t0 := time.Unix(1700007000, 0)
	fsA := newDirSyncFakeFS()
	fsA.putFile("/srv/a/copied.txt", "precious-data", t0)
	fsB := newDirSyncFakeFS()
	fsB.mkdirAll("/srv/b")

	state, w, _, _ := newTwoRemoteSFTPWorkspace(t, fsA, fsB, "/srv/a", "/srv/b")
	w.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})

	// Sync A -> B: copied.txt now exists on both A and B.
	w.click(hitSFTPDirSyncStart)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.syncing && w.dirSync.syncFinished
	})
	if !w.dirSync.inventoryStale {
		t.Fatal("expected inventoryStale=true after A -> B write")
	}

	// Reversing direction to B -> A must invalidate the pre-sync inventory and
	// re-compare rather than showing copied.txt as an extra file on A.
	w.click(hitSFTPDirSyncDirBA)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})
	if w.dirSync.direction != sftpclient.SyncBToA {
		t.Fatal("expected SyncBToA")
	}
	if len(w.dirSync.plan) != 0 {
		t.Fatalf("expected 0 diffs after reversing direction post-sync, got %+v", w.dirSync.plan)
	}
}

func TestSFTPDirSyncSameServerStagedPublishProtectsExistingFiles(t *testing.T) {
	origTime := time.Unix(1700009000, 0)
	items := []sftpclient.SyncPlanItem{
		{RelPath: "nested", IsDir: true, Action: sftpclient.SyncActionCopy, Selected: true},
		{RelPath: "nested/new.txt", Action: sftpclient.SyncActionCopy, Selected: true},
		{
			RelPath:  "existing.txt",
			Action:   sftpclient.SyncActionUpdate,
			Selected: true,
			Dest:     &sftpclient.SyncEntry{RelPath: "existing.txt", Size: int64(len("original-v1")), ModTime: origTime},
		},
	}
	script := buildSameServerDirectSyncScript("/srv/src", "/srv/dst", items)
	for _, want := range []string{
		"publish_checked()",
		"motty-direct-no-rename",
		"motty-direct-dest-changed",
		"trap cleanup_stage EXIT",
		"motty-direct-sync-started",
		`mktemp './.motty-sync.XXXXXX'`,
		`mktemp './nested/.motty-sync.XXXXXX'`,
		`publish_checked "$st_0" './nested/new.txt' absent 0 -1`,
		`publish_checked "$st_1" './existing.txt' file 11 1700009000`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("buildSameServerDirectSyncScript missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "mv -f") || strings.Contains(script, "mv --") {
		t.Fatalf("script must require rename-only publication instead of mv:\n%s", script)
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Run the generated POSIX script against real temp directories to verify:
	// 1) A Phase-1 failure leaves existing destination files intact and removes staging.
	// 2) A complete run atomically replaces existing files and removes staging.
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "existing.txt"), []byte("new-version-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstExisting := filepath.Join(dstDir, "existing.txt")
	if err := os.WriteFile(dstExisting, []byte("original-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dstExisting, origTime, origTime); err != nil {
		t.Fatal(err)
	}

	// Missing second file ("missing.txt") fails in Phase 1 before publish.
	failItems := []sftpclient.SyncPlanItem{
		items[2],
		{RelPath: "missing.txt", Action: sftpclient.SyncActionCopy, Selected: true},
	}
	failScript := buildSameServerDirectSyncScript(srcDir, dstDir, failItems)
	cmd := osexec.Command("sh", "-c", failScript)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected Phase-1 failure for missing source, got success: %s", out)
	}
	if strings.Contains(string(out), "motty-direct-sync-started") {
		t.Fatalf("publish started despite Phase-1 failure: %s", out)
	}
	got, readErr := os.ReadFile(dstExisting)
	if readErr != nil || string(got) != "original-v1" {
		t.Fatalf("existing.txt after aborted staging = %q (%v), want original-v1", got, readErr)
	}
	entries, _ := os.ReadDir(dstDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".motty-sync.") {
			t.Fatalf("leftover staging file %q after failure", e.Name())
		}
	}

	// Now create nested/new.txt and verify staged atomic publish succeeds cleanly.
	if err := os.MkdirAll(filepath.Join(srcDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "nested", "new.txt"), []byte("nested-body"), 0o644); err != nil {
		t.Fatal(err)
	}
	okScript := buildSameServerDirectSyncScript(srcDir, dstDir, items)
	if out, err := osexec.Command("sh", "-c", okScript).CombinedOutput(); err != nil {
		t.Fatalf("staged direct sync failed: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(dstExisting); err != nil || string(got) != "new-version-v2" {
		t.Fatalf("existing.txt = %q (%v), want new-version-v2", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dstDir, "nested", "new.txt")); err != nil || string(got) != "nested-body" {
		t.Fatalf("nested/new.txt = %q (%v), want nested-body", got, err)
	}
	for _, dir := range []string{dstDir, filepath.Join(dstDir, "nested")} {
		entries, _ = os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".motty-sync.") {
				t.Fatalf("leftover staging file %q in %q after success", e.Name(), dir)
			}
		}
	}
}

func TestSFTPDirSyncNestedMountStagesOnTargetFilesystemAndRequiresRenameOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}

	// Simulate a nested destination mount: dstRoot is read-only (0555), while
	// dstRoot/mnt is a writable nested mount (0755). Staging under dstRoot would
	// fail or cross filesystems; staging inside ./mnt succeeds on the target fs.
	origTime := time.Unix(1700009100, 0)
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	srcMnt := filepath.Join(srcDir, "mnt")
	dstMnt := filepath.Join(dstDir, "mnt")
	if err := os.MkdirAll(srcMnt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstMnt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcMnt, "data.bin"), []byte("updated-on-mount"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstData := filepath.Join(dstMnt, "data.bin")
	if err := os.WriteFile(dstData, []byte("original-on-mount"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dstData, origTime, origTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dstDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dstDir, 0o755) })

	items := []sftpclient.SyncPlanItem{
		{
			RelPath:  "mnt/data.bin",
			Action:   sftpclient.SyncActionUpdate,
			Selected: true,
			Dest:     &sftpclient.SyncEntry{RelPath: "mnt/data.bin", Size: int64(len("original-on-mount")), ModTime: origTime},
		},
	}

	// 1) Verify rename-only failure (simulated EXDEV from rename(2)) refuses to
	// copy over the destination file and cleans up the sibling staging file.
	fakeBin := t.TempDir()
	exdevPython := filepath.Join(fakeBin, "python3")
	if err := os.WriteFile(exdevPython, []byte("#!/bin/sh\necho 'OSError: [Errno 18] Invalid cross-device link' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := buildSameServerDirectSyncScript(srcDir, dstDir, items)
	exdevCmd := osexec.Command("sh", "-c", script)
	exdevCmd.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
	if out, err := exdevCmd.CombinedOutput(); err == nil {
		t.Fatalf("expected EXDEV rename failure, got success: %s", out)
	}
	if got, err := os.ReadFile(dstData); err != nil || string(got) != "original-on-mount" {
		t.Fatalf("EXDEV failure modified destination file: %q (%v)", got, err)
	}
	mntEntries, _ := os.ReadDir(dstMnt)
	for _, e := range mntEntries {
		if strings.HasPrefix(e.Name(), ".motty-sync.") {
			t.Fatalf("leftover staging file %q on nested mount after EXDEV", e.Name())
		}
	}

	// 2) Verify missing rename-only tool causes runSameServerDirectSync to return
	// ErrDirectUnsupported before touching anything (safe relay fallback).
	err := runSameServerDirectSync(context.Background(), func(_ context.Context, _ string, _ []byte, _ int) ([]byte, error) {
		return []byte("motty-direct-no-rename\n"), errors.New("exit status 1")
	}, srcDir, dstDir, items)
	if !errors.Is(err, sftpclient.ErrDirectUnsupported) {
		t.Fatalf("expected ErrDirectUnsupported when no rename-only tool exists, got %v", err)
	}

	// 3) Verify actual staged rename-only publish succeeds directly inside the
	// writable nested mount even while dstRoot itself is read-only.
	if out, err := osexec.Command("sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("nested mount staged publish failed: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(dstData); err != nil || string(got) != "updated-on-mount" {
		t.Fatalf("nested mount data.bin = %q (%v), want updated-on-mount", got, err)
	}
	mntEntries, _ = os.ReadDir(dstMnt)
	for _, e := range mntEntries {
		if strings.HasPrefix(e.Name(), ".motty-sync.") {
			t.Fatalf("leftover staging file %q on nested mount after publish", e.Name())
		}
	}
}

func TestSFTPDirSyncDirectPublishRevalidatesDestinationWhileStaged(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	realCP, err := osexec.LookPath("cp")
	if err != nil {
		t.Skip("cp not available")
	}

	// Case A: SyncActionUpdate — destination is edited while the staged file is
	// being copied, right before publish_checked runs.
	origTime := time.Unix(1700009500, 0)
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "app.conf"), []byte("from-source"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstConf := filepath.Join(dstDir, "app.conf")
	if err := os.WriteFile(dstConf, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dstConf, origTime, origTime); err != nil {
		t.Fatal(err)
	}

	// Wrap cp so it finishes staging into $st_0 and immediately edits app.conf
	// before publish_checked runs.
	fakeBin := t.TempDir()
	cpWrapper := filepath.Join(fakeBin, "cp")
	cpScript := "#!/bin/sh\n" + shellQuote(realCP) + " \"$@\" || exit $?\nprintf 'edited-while-staged' > " + shellQuote(dstConf) + "\n"
	if err := os.WriteFile(cpWrapper, []byte(cpScript), 0o755); err != nil {
		t.Fatal(err)
	}

	updateItems := []sftpclient.SyncPlanItem{
		{
			RelPath:  "app.conf",
			Action:   sftpclient.SyncActionUpdate,
			Selected: true,
			Dest:     &sftpclient.SyncEntry{RelPath: "app.conf", Size: int64(len("v1")), ModTime: origTime},
		},
	}
	runWithEnv := func(envPath string) func(context.Context, string, []byte, int) ([]byte, error) {
		return func(_ context.Context, command string, input []byte, _ int) ([]byte, error) {
			cmd := osexec.Command("sh", "-c", command)
			cmd.Env = append(os.Environ(), "PATH="+envPath)
			cmd.Stdin = bytes.NewReader(input)
			out, runErr := cmd.CombinedOutput()
			return out, runErr
		}
	}

	updateErr := runSameServerDirectSync(context.Background(), runWithEnv(fakeBin+":"+os.Getenv("PATH")), srcDir, dstDir, updateItems)
	if !errors.Is(updateErr, sftpclient.ErrSyncDestChanged) {
		t.Fatalf("expected ErrSyncDestChanged when destination edited during staging, got %v", updateErr)
	}
	if got, err := os.ReadFile(dstConf); err != nil || string(got) != "edited-while-staged" {
		t.Fatalf("app.conf was clobbered despite mid-staging edit: %q (%v)", got, err)
	}
	entries, _ := os.ReadDir(dstDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".motty-sync.") {
			t.Fatalf("leftover staging file %q after update conflict", e.Name())
		}
	}

	// Case B: SyncActionCopy (expected absent) — destination file is created
	// while the staged copy is being written.
	if err := os.WriteFile(filepath.Join(srcDir, "new.conf"), []byte("new-from-source"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstNew := filepath.Join(dstDir, "new.conf")
	cpScriptNew := "#!/bin/sh\n" + shellQuote(realCP) + " \"$@\" || exit $?\nprintf 'created-while-staged' > " + shellQuote(dstNew) + "\n"
	if err := os.WriteFile(cpWrapper, []byte(cpScriptNew), 0o755); err != nil {
		t.Fatal(err)
	}
	copyItems := []sftpclient.SyncPlanItem{
		{RelPath: "new.conf", Action: sftpclient.SyncActionCopy, Selected: true},
	}
	copyErr := runSameServerDirectSync(context.Background(), runWithEnv(fakeBin+":"+os.Getenv("PATH")), srcDir, dstDir, copyItems)
	if !errors.Is(copyErr, sftpclient.ErrSyncDestChanged) {
		t.Fatalf("expected ErrSyncDestChanged when new destination created during staging, got %v", copyErr)
	}
	if got, err := os.ReadFile(dstNew); err != nil || string(got) != "created-while-staged" {
		t.Fatalf("new.conf was clobbered despite mid-staging creation: %q (%v)", got, err)
	}
	entries, _ = os.ReadDir(dstDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".motty-sync.") {
			t.Fatalf("leftover staging file %q after copy conflict", e.Name())
		}
	}

	// Case C: cross-server rsync route cannot validate compared destination
	// identity at the publish boundary, so it must return ErrDirectUnsupported
	// to fall back to the checked relay path.
	if err := runRemoteDirectSync(context.Background(), nil, "/a", "/b", "u@h", 22, "host ssh-ed25519 AAAA", copyItems, nil); !errors.Is(err, sftpclient.ErrDirectUnsupported) {
		t.Fatalf("expected cross-server direct sync to route via relay (ErrDirectUnsupported), got %v", err)
	}
}

func TestSFTPDirSyncPartialPublishDoesNotReplayPublishedItems(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	realPython, err := osexec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}

	origTime := time.Unix(1700009700, 0)
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "first.txt"), []byte("new-first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "second.txt"), []byte("new-second"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstFirst := filepath.Join(dstDir, "first.txt")
	if err := os.WriteFile(dstFirst, []byte("old-first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dstFirst, origTime, origTime); err != nil {
		t.Fatal(err)
	}

	// Wrap python3 so publishing first.txt succeeds via the real helper, while
	// publishing second.txt simulates os.link returning EPERM (exit 3 +
	// motty-direct-no-rename). Because publication has already started and
	// first.txt was published, runDirectThenRelaySync must NOT fall back to SFTP
	// or replay first.txt.
	fakeBin := t.TempDir()
	pyWrapper := filepath.Join(fakeBin, "python3")
	wrapperScript := "#!/bin/sh\n" +
		`for arg in "$@"; do` + "\n" +
		`  if [ "$arg" = "./second.txt" ]; then` + "\n" +
		`    echo motty-direct-no-rename >&2` + "\n" +
		`    exit 3` + "\n" +
		`  fi` + "\n" +
		`done` + "\n" +
		`exec ` + shellQuote(realPython) + ` "$@"` + "\n"
	if err := os.WriteFile(pyWrapper, []byte(wrapperScript), 0o755); err != nil {
		t.Fatal(err)
	}

	items := []sftpclient.SyncPlanItem{
		{
			RelPath:    "first.txt",
			Action:     sftpclient.SyncActionUpdate,
			Selected:   true,
			BytesTotal: int64(len("new-first")),
			Dest:       &sftpclient.SyncEntry{RelPath: "first.txt", Size: int64(len("old-first")), ModTime: origTime},
		},
		{
			RelPath:    "second.txt",
			Action:     sftpclient.SyncActionCopy,
			Selected:   true,
			BytesTotal: int64(len("new-second")),
		},
	}

	execLocal := func(_ context.Context, command string, input []byte, _ int) ([]byte, error) {
		cmd := osexec.Command("sh", "-c", command)
		cmd.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
		cmd.Stdin = bytes.NewReader(input)
		return cmd.CombinedOutput()
	}

	directRunner := func(ctx context.Context, copyItems []sftpclient.SyncPlanItem, _ func(int64, int64)) error {
		return runSameServerDirectSync(ctx, execLocal, srcDir, dstDir, copyItems)
	}

	var relayOpens int
	countingSide := func(root string) sftpclient.SyncSide {
		return sftpclient.SyncSide{
			Root: root,
			OpenRemote: func() (sftpclient.Remote, error) {
				relayOpens++
				return nil, errors.New("unexpected SFTP replay")
			},
		}
	}

	finalStates := map[string]sftpclient.SyncItemState{}
	summary, fellBack := runDirectThenRelaySync(
		context.Background(),
		directRunner,
		countingSide(srcDir),
		countingSide(dstDir),
		items,
		func(ev sftpclient.SyncItemEvent) {
			finalStates[ev.RelPath] = ev.State
		},
	)
	if fellBack {
		t.Fatal("expected fellBack=false once publication has started")
	}
	if relayOpens != 0 {
		t.Fatalf("SFTP relay was invoked %d times after partial direct publish, want 0", relayOpens)
	}
	if summary.Succeeded != 1 || summary.Failed != 1 || summary.Total != 2 {
		t.Fatalf("partial publish summary = %+v, want Succeeded=1 Failed=1 Total=2", summary)
	}
	if finalStates["first.txt"] != sftpclient.SyncItemDone {
		t.Fatalf("first.txt final state = %v, want SyncItemDone", finalStates["first.txt"])
	}
	if finalStates["second.txt"] != sftpclient.SyncItemFailed {
		t.Fatalf("second.txt final state = %v, want SyncItemFailed", finalStates["second.txt"])
	}
	if got, err := os.ReadFile(dstFirst); err != nil || string(got) != "new-first" {
		t.Fatalf("dst first.txt = %q (%v), want new-first", got, err)
	}
	if _, err := os.Lstat(filepath.Join(dstDir, "second.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second.txt should not exist after publish failure, stat err = %v", err)
	}
	entries, _ := os.ReadDir(dstDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".motty-sync.") {
			t.Fatalf("leftover staging file %q after partial publish failure", e.Name())
		}
	}
}

func TestSFTPDirSyncRetryAfterDestinationChangesProtectsDest(t *testing.T) {
	t0 := time.Unix(1700008000, 0)
	tNew := t0.Add(60 * time.Second)

	// Case A: sibling copy succeeded (inventoryStale=true) while delete failed.
	// Retry must NOT reuse the stale delete.
	fsA := newDirSyncFakeFS()
	fsA.putFile("/srv/a/ok.txt", "from-a", t0)
	fsB := newDirSyncFakeFS()
	fsB.putFile("/srv/b/extra.txt", "old-b", t0)
	fsB.failRemove["/srv/b/extra.txt"] = errors.New("busy")

	state, w, _, _ := newTwoRemoteSFTPWorkspace(t, fsA, fsB, "/srv/a", "/srv/b")
	w.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})
	w.click(hitSFTPDirSyncDeleteExtra)
	w.click(hitSFTPDirSyncStart)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.syncing && w.dirSync.syncFinished
	})
	if !w.dirSync.inventoryStale {
		t.Fatal("expected inventoryStale=true after ok.txt succeeded")
	}

	// Clear remove failure and change destination file; stale delete must NOT be retryable.
	fsB.mu.Lock()
	delete(fsB.failRemove, "/srv/b/extra.txt")
	fsB.mu.Unlock()
	fsB.putFile("/srv/b/extra.txt", "modified-content", tNew)

	if c := w.dirSync.counts(); c.retryableFailCnt != 0 {
		t.Fatalf("expected 0 retryable failures for stale delete, got %+v", c)
	}
	w.click(hitSFTPDirSyncRetry)
	if w.dirSync.syncing {
		t.Fatal("stale delete retry should not start")
	}
	if got := fsB.nodes["/srv/b/extra.txt"]; got == nil || string(got.data) != "modified-content" {
		t.Fatalf("extra.txt was modified or deleted on stale retry: %+v", got)
	}

	// Case B: zero sibling writes (inventoryStale=false), delete failed, destination
	// changes externally, then user clicks Retry failed -> destination identity check
	// must abort deletion and preserve the changed file.
	fsA2 := newDirSyncFakeFS()
	fsA2.mkdirAll("/srv/a")
	fsB2 := newDirSyncFakeFS()
	fsB2.putFile("/srv/b/extra.txt", "old-b", t0)
	fsB2.failRemove["/srv/b/extra.txt"] = errors.New("temporary lock")

	state2, w2, _, _ := newTwoRemoteSFTPWorkspace(t, fsA2, fsB2, "/srv/a", "/srv/b")
	w2.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state2, func() bool {
		return !w2.dirSync.comparing && w2.dirSync.hasCompare
	})
	w2.click(hitSFTPDirSyncDeleteExtra)
	w2.click(hitSFTPDirSyncStart)
	waitSFTPWorkspace(t, state2, func() bool {
		return !w2.dirSync.syncing && w2.dirSync.syncFinished
	})
	if w2.dirSync.inventoryStale {
		t.Fatal("expected inventoryStale=false when zero writes succeeded")
	}

	fsB2.mu.Lock()
	delete(fsB2.failRemove, "/srv/b/extra.txt")
	fsB2.mu.Unlock()
	fsB2.putFile("/srv/b/extra.txt", "externally-updated", tNew)

	w2.click(hitSFTPDirSyncRetry)
	waitSFTPWorkspace(t, state2, func() bool {
		return !w2.dirSync.syncing && w2.dirSync.syncFinished
	})
	if w2.dirSync.syncFailed != 1 || w2.dirSync.syncDone != 0 {
		t.Fatalf("expected retry to abort with identity mismatch: done=%d failed=%d", w2.dirSync.syncDone, w2.dirSync.syncFailed)
	}
	if got := fsB2.nodes["/srv/b/extra.txt"]; got == nil || string(got.data) != "externally-updated" {
		t.Fatalf("externally updated extra.txt was deleted: %+v", got)
	}
}

func TestSFTPDirSyncRejectsNestedRoots(t *testing.T) {
	if !remotePathsOverlap("/srv/app", "/srv/app/sub") || !remotePathsOverlap("/srv/app/sub", "/srv/app") {
		t.Fatal("expected nested remote paths to be rejected")
	}
	if remotePathsOverlap("/srv/app", "/srv/app2") {
		t.Fatal("sibling remote paths with common prefix should be allowed")
	}
	base := t.TempDir()
	sub := filepath.Join(base, "sub")
	if !localPathsOverlap(base, sub) || !localPathsOverlap(sub, base) {
		t.Fatal("expected nested local paths to be rejected")
	}

	// Verify symlinked local roots (alias -> data, A = alias/src vs B = data)
	// are detected as overlapping by localPathsOverlap AND same-server direct sync.
	dataDir := filepath.Join(base, "data")
	srcDir := filepath.Join(dataDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(srcDir, "a.txt")
	if err := os.WriteFile(srcFile, []byte("keep-source"), 0o644); err != nil {
		t.Fatal(err)
	}
	aliasDir := filepath.Join(base, "alias")
	if err := os.Symlink(dataDir, aliasDir); err == nil {
		aliasSrc := filepath.Join(aliasDir, "src")
		if !localPathsOverlap(aliasSrc, dataDir) || !localPathsOverlap(dataDir, aliasSrc) {
			t.Fatalf("expected symlinked roots %q and %q to overlap", aliasSrc, dataDir)
		}
		if runtime.GOOS != "windows" {
			items := []sftpclient.SyncPlanItem{
				{RelPath: "a.txt", Action: sftpclient.SyncActionCopy, Selected: true},
			}
			runStdin := func(_ context.Context, command string, input []byte, _ int) ([]byte, error) {
				cmd := osexec.Command("sh", "-c", command)
				cmd.Stdin = bytes.NewReader(input)
				return cmd.CombinedOutput()
			}
			if err := runSameServerDirectSync(context.Background(), runStdin, aliasSrc, dataDir, items); !errors.Is(err, sftpclient.ErrSyncRootsOverlap) {
				t.Fatalf("expected ErrSyncRootsOverlap from same-server direct sync on alias/src -> data, got %v", err)
			}
			if got, err := os.ReadFile(srcFile); err != nil || string(got) != "keep-source" {
				t.Fatalf("source data/src/a.txt damaged: %q (%v)", got, err)
			}
		}
	}
}

func TestSFTPDirSyncExcludeEditInvalidatesPlanAndRetries(t *testing.T) {
	t0 := time.Unix(1700009900, 0)

	// Part 1: editing exclusions after comparison invalidates an active delete plan.
	fsA := newDirSyncFakeFS()
	fsA.mkdirAll("/srv/a")
	fsB := newDirSyncFakeFS()
	fsB.putFile("/srv/b/extra.txt", "do-not-delete", t0)

	state, w, _, _ := newTwoRemoteSFTPWorkspace(t, fsA, fsB, "/srv/a", "/srv/b")
	w.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})
	w.click(hitSFTPDirSyncDeleteExtra)
	if !w.dirSync.deleteExtra || w.dirSync.counts().selectedDel != 1 {
		t.Fatalf("expected 1 delete scheduled before exclude edit, got deleteExtra=%v counts=%+v", w.dirSync.deleteExtra, w.dirSync.counts())
	}

	// User changes exclusions after comparison without clicking Compare.
	w.dirSync.excludeEditor.Insert(", extra.txt")
	if c := w.dirSync.counts(); c.selectedTotal != 0 || c.selectedDel != 0 {
		t.Fatalf("expected 0 selectable items after exclude edit, got %+v", c)
	}
	w.click(hitSFTPDirSyncStart)
	if w.dirSync.syncing {
		t.Fatal("stale delete plan must not start after exclusions changed")
	}
	if w.dirSync.hasCompare || w.dirSync.deleteExtra || len(w.dirSync.plan) != 0 {
		t.Fatalf("plan was not invalidated after exclude edit: hasCompare=%v deleteExtra=%v len=%d", w.dirSync.hasCompare, w.dirSync.deleteExtra, len(w.dirSync.plan))
	}
	if got := fsB.nodes["/srv/b/extra.txt"]; got == nil || string(got.data) != "do-not-delete" {
		t.Fatalf("extra.txt was deleted despite exclusion edit: %+v", got)
	}

	// Part 2: editing exclusions also invalidates pending retries.
	fsA2 := newDirSyncFakeFS()
	fsA2.putFile("/srv/a/retryme.txt", "payload", t0)
	fsB2 := newDirSyncFakeFS()
	fsB2.mkdirAll("/srv/b")
	fsB2.failWrite["/srv/b/retryme.txt"] = errors.New("temporary rename error")

	state2, w2, _, _ := newTwoRemoteSFTPWorkspace(t, fsA2, fsB2, "/srv/a", "/srv/b")
	w2.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state2, func() bool {
		return !w2.dirSync.comparing && w2.dirSync.hasCompare
	})
	w2.click(hitSFTPDirSyncStart)
	waitSFTPWorkspace(t, state2, func() bool {
		return !w2.dirSync.syncing && w2.dirSync.syncFinished
	})
	if c := w2.dirSync.counts(); c.retryableFailCnt != 1 {
		t.Fatalf("expected 1 retryable failure before exclude edit, got %+v", c)
	}

	// Clear write error, then change exclusions -> retry must be blocked & cleared.
	fsB2.mu.Lock()
	delete(fsB2.failWrite, "/srv/b/retryme.txt")
	fsB2.mu.Unlock()
	w2.dirSync.excludeEditor.Insert(", retryme.txt")
	if c := w2.dirSync.counts(); c.retryableFailCnt != 0 {
		t.Fatalf("expected 0 retryable failures after exclude edit, got %+v", c)
	}
	w2.click(hitSFTPDirSyncRetry)
	if w2.dirSync.syncing {
		t.Fatal("stale retry must not run after exclusions changed")
	}
	if _, exists := fsB2.nodes["/srv/b/retryme.txt"]; exists {
		t.Fatal("retryme.txt should not have been synced after exclusion edit")
	}
}

type hookedReadDirRemote struct {
	sftpclient.Remote
	afterReadDir func(dir string)
}

func (r hookedReadDirRemote) ReadDir(dir string) ([]os.FileInfo, error) {
	entries, err := r.Remote.ReadDir(dir)
	if r.afterReadDir != nil {
		r.afterReadDir(dir)
	}
	return entries, err
}

func TestSFTPDirSyncRejectsLateResultsFromPreviousDialogInstance(t *testing.T) {
	t0 := time.Unix(1700010000, 0)

	fsA := newDirSyncFakeFS()
	fsA.putFile("/srv/a/same.txt", "same", t0)
	fsB := newDirSyncFakeFS()
	fsB.putFile("/srv/b/same.txt", "same", t0)
	fsB.putFile("/srv/b/from_first.txt", "stale-from-dialog-1", t0)
	fsB.putFile("/srv/b2/same.txt", "same", t0)

	state, w, _, tabB := newTwoRemoteSFTPWorkspace(t, fsA, fsB, "/srv/a", "/srv/b")

	// Signal as soon as dialog #1 finishes reading /srv/b. Without calling
	// state.Wake() yet, dialog #1's CompareDirectories completes with err==nil
	// and queues its stale from_first.txt result on the UI queue.
	firstReadDone := make(chan struct{})
	var firstOnce sync.Once
	tabB.view.openFiles = func() (sftpclient.Remote, error) {
		base, err := fsB.open()
		if err != nil {
			return nil, err
		}
		return hookedReadDirRemote{
			Remote: base,
			afterReadDir: func(dir string) {
				if dir == "/srv/b" {
					firstOnce.Do(func() { close(firstReadDone) })
				}
			},
		}, nil
	}

	// Open dialog instance #1 and let its compare complete and enqueue its UI post
	// without draining the UI queue yet.
	w.click(hitSFTPDirSync)
	select {
	case <-firstReadDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dialog #1 compare to read /srv/b")
	}
	time.Sleep(30 * time.Millisecond)

	// Close dialog #1, switch pane B to /srv/b2 (identical to /srv/a), and open
	// dialog #2 BEFORE draining dialog #1's queued result.
	w.closeDirSync()
	tabB.view.path = "/srv/b2"
	tabB.view.sftpFolder.path = "/srv/b2"
	tabB.view.openFiles = fsB.open
	w.click(hitSFTPDirSync)

	// Now drain all queued UI posts (both dialog #1's late result and dialog #2's).
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})

	// Dialog #2 must reject the late result from dialog #1 and reflect /srv/b2 (0 diffs).
	if !w.dirSync.open || !w.dirSync.hasCompare || w.dirSync.sideB.root != "/srv/b2" {
		t.Fatalf("dialog #2 corrupted by late result: open=%v hasCompare=%v root=%q", w.dirSync.open, w.dirSync.hasCompare, w.dirSync.sideB.root)
	}
	if len(w.dirSync.plan) != 0 {
		t.Fatalf("late result from dialog #1 overwrote dialog #2 plan: %+v", w.dirSync.plan)
	}
}

func TestSFTPDirSyncUIProtectedSymlinkAndDirectTruncatedSource(t *testing.T) {
	t0 := time.Unix(1700010500, 0)

	// Part 1: toggling Delete extra in the UI must NOT mark entries under a
	// skipped symlink (A/x) for deletion on B (B/x/old).
	fsA := newDirSyncFakeFS()
	fsA.mkdirAll("/srv/a")
	fsA.mu.Lock()
	fsA.nodes["/srv/a/x"] = &dirSyncFakeNode{name: "x", mode: os.ModeSymlink | 0o777, modTime: t0}
	fsA.mu.Unlock()
	fsB := newDirSyncFakeFS()
	fsB.putFile("/srv/b/x/old", "keep-me", t0)

	state, w, _, _ := newTwoRemoteSFTPWorkspace(t, fsA, fsB, "/srv/a", "/srv/b")
	w.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})
	w.click(hitSFTPDirSyncDeleteExtra)
	for _, item := range w.dirSync.plan {
		if item.Action != sftpclient.SyncActionNone || item.Selected {
			t.Fatalf("UI setDeleteExtra scheduled skipped symlink descendant %+v", item)
		}
	}
	w.click(hitSFTPDirSyncStart)
	if w.dirSync.syncing {
		t.Fatal("protected symlink plan should not start sync")
	}
	if got := fsB.nodes["/srv/b/x/old"]; got == nil || string(got.data) != "keep-me" {
		t.Fatalf("/srv/b/x/old was deleted via UI toggle: %+v", got)
	}

	// Part 2: same-server direct sync rejects a source file truncated after Compare.
	if runtime.GOOS == "windows" {
		return
	}
	srcTime := time.Unix(1700010600, 0)
	dstTime := time.Unix(1700010500, 0)
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "app.conf")
	dstFile := filepath.Join(dstDir, "app.conf")
	if err := os.WriteFile(srcFile, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(srcFile, srcTime, srcTime); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstFile, []byte("original-dst"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dstFile, dstTime, dstTime); err != nil {
		t.Fatal(err)
	}

	// Plan expects 12-byte source, but live srcFile has been truncated to 0 bytes.
	items := []sftpclient.SyncPlanItem{
		{
			RelPath:  "app.conf",
			Action:   sftpclient.SyncActionUpdate,
			Selected: true,
			Source:   &sftpclient.SyncEntry{RelPath: "app.conf", Size: 12, ModTime: srcTime},
			Dest:     &sftpclient.SyncEntry{RelPath: "app.conf", Size: int64(len("original-dst")), ModTime: dstTime},
		},
	}
	execLocal := func(_ context.Context, command string, input []byte, _ int) ([]byte, error) {
		cmd := osexec.Command("sh", "-c", command)
		cmd.Stdin = bytes.NewReader(input)
		return cmd.CombinedOutput()
	}
	err := runSameServerDirectSync(context.Background(), execLocal, srcDir, dstDir, items)
	if !errors.Is(err, sftpclient.ErrSyncSourceChanged) {
		t.Fatalf("expected ErrSyncSourceChanged when source truncated, got %v", err)
	}
	if got, err := os.ReadFile(dstFile); err != nil || string(got) != "original-dst" {
		t.Fatalf("dst app.conf was overwritten by truncated source: %q (%v)", got, err)
	}
	entries, _ := os.ReadDir(dstDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".motty-sync.") {
			t.Fatalf("leftover staging file %q after truncated source abort", e.Name())
		}
	}
}

func TestSFTPDirSyncDirectStdinLargeBatchAndSkipDeletesOnFailure(t *testing.T) {
	t0 := time.Unix(1700011000, 0)

	// Part 1: runDirectThenRelaySync skips destination deletions when direct copy fails.
	fsA := newDirSyncFakeFS()
	fsA.putFile("/a/new.txt", "payload", t0)
	fsB := newDirSyncFakeFS()
	fsB.putFile("/b/old.txt", "keep-when-copy-fails", t0)

	sideA := sftpclient.SyncSide{Root: "/a", OpenRemote: fsA.open}
	sideB := sftpclient.SyncSide{Root: "/b", OpenRemote: fsB.open}
	res, err := sftpclient.CompareDirectories(context.Background(), sideA, sideB, sftpclient.CompareOptions{})
	if err != nil {
		t.Fatalf("CompareDirectories: %v", err)
	}
	plan := sftpclient.BuildSyncPlan(res, sftpclient.SyncAToB, true)
	failingDirect := func(context.Context, []sftpclient.SyncPlanItem, func(int64, int64)) error {
		return errors.New("connection dropped mid-copy")
	}
	finalStates := map[string]sftpclient.SyncItemEvent{}
	sum, fellBack := runDirectThenRelaySync(context.Background(), failingDirect, sideA, sideB, plan, func(ev sftpclient.SyncItemEvent) {
		finalStates[ev.RelPath] = ev
	})
	if fellBack {
		t.Fatal("expected fellBack=false on non-unsupported error")
	}
	if sum.Succeeded != 0 || sum.Failed != 2 {
		t.Fatalf("summary = %+v, want 0 succeeded, 2 failed", sum)
	}
	if finalStates["old.txt"].State != sftpclient.SyncItemFailed || !strings.Contains(finalStates["old.txt"].Err, "skipped deletion") {
		t.Fatalf("old.txt event = %+v, want skipped deletion failure", finalStates["old.txt"])
	}
	if got := fsB.nodes["/b/old.txt"]; got == nil || string(got.data) != "keep-when-copy-fails" {
		t.Fatalf("/b/old.txt was deleted despite direct copy failure: %+v", got)
	}

	// Part 2: UI Delete extra toggle keeps case-aliased B/docs/a.txt non-actionable.
	fsA2 := newDirSyncFakeFS()
	fsA2.putFile("/srv/a/Docs/a.txt", "from-a", t0)
	fsB2 := newDirSyncFakeFS()
	fsB2.putFile("/srv/b/docs/a.txt", "keep-b-docs", t0)
	state2, w2, _, _ := newTwoRemoteSFTPWorkspace(t, fsA2, fsB2, "/srv/a", "/srv/b")
	w2.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state2, func() bool {
		return !w2.dirSync.comparing && w2.dirSync.hasCompare
	})
	w2.click(hitSFTPDirSyncDeleteExtra)
	for _, item := range w2.dirSync.plan {
		if item.Action != sftpclient.SyncActionNone || item.Selected {
			t.Fatalf("UI setDeleteExtra scheduled case-aliased path %+v", item)
		}
	}
	w2.click(hitSFTPDirSyncStart)
	if w2.dirSync.syncing {
		t.Fatal("case-aliased plan should not start sync")
	}
	if got := fsB2.nodes["/srv/b/docs/a.txt"]; got == nil || string(got.data) != "keep-b-docs" {
		t.Fatalf("/srv/b/docs/a.txt was deleted despite case conflict: %+v", got)
	}

	// Part 3: same-server direct sync streams large scripts (>128 KiB) over stdin
	// using a constant short command ("sh -s 2>&1") rather than argv.
	if runtime.GOOS == "windows" {
		return
	}
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	const fileCount = 260
	var largeItems []sftpclient.SyncPlanItem
	for i := range fileCount {
		// Use moderately long relative paths so the generated script exceeds
		// Linux's 128 KiB MAX_ARG_STRLEN per-argument limit.
		rel := fmt.Sprintf("batch_directory_segment_%03d/long_filename_payload_entry_%03d.txt", i/20, i)
		fullSrc := filepath.Join(srcDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(fullSrc), 0o755); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf("file-body-%03d", i)
		if err := os.WriteFile(fullSrc, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(fullSrc, t0, t0); err != nil {
			t.Fatal(err)
		}
		largeItems = append(largeItems, sftpclient.SyncPlanItem{
			RelPath:    rel,
			Action:     sftpclient.SyncActionCopy,
			Selected:   true,
			BytesTotal: int64(len(body)),
			Source:     &sftpclient.SyncEntry{RelPath: rel, Size: int64(len(body)), ModTime: t0},
		})
	}
	var gotCmd string
	var gotInputLen int
	runStdin := func(_ context.Context, command string, input []byte, _ int) ([]byte, error) {
		gotCmd = command
		gotInputLen = len(input)
		cmd := osexec.Command("sh", "-c", command)
		cmd.Stdin = bytes.NewReader(input)
		return cmd.CombinedOutput()
	}
	if err := runSameServerDirectSync(context.Background(), runStdin, srcDir, dstDir, largeItems); err != nil {
		t.Fatalf("large stdin direct sync failed: %v", err)
	}
	if len(gotCmd) > 32 {
		t.Fatalf("command argv too long (%d bytes): %q; script must be streamed on stdin", len(gotCmd), gotCmd)
	}
	if gotInputLen <= 128*1024 {
		t.Fatalf("expected generated script > 128 KiB to test MAX_ARG_STRLEN, got %d bytes", gotInputLen)
	}
	for i := range fileCount {
		rel := largeItems[i].RelPath
		want := fmt.Sprintf("file-body-%03d", i)
		got, err := os.ReadFile(filepath.Join(dstDir, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Fatalf("dst %s = %q (%v), want %q", rel, got, err, want)
		}
	}
}

func TestSFTPDirSyncMixedLocalRemoteDisablesDestructiveInUI(t *testing.T) {
	t0 := time.Unix(1700012500, 0)

	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "from_local.txt"), []byte("copy-ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "swap"), []byte("local-file"), 0o644); err != nil {
		t.Fatal(err)
	}

	fsB := newDirSyncFakeFS()
	fsB.putFile("/data/src/a.txt", "source-on-shared-storage", t0)
	fsB.putFile("/data/extra_remote.txt", "keep-remote-extra", t0)
	fsB.putFile("/data/swap/inside.txt", "keep-remote-dir", t0)

	state := newTestState(t, testOptions(t))
	w := state.ensureSFTPWorkspace()
	state.sftpWorkspaceInitialized = true

	tabA := w.newLocalPaneTab(0, localDir)
	tabA.view.lfolder.path = localDir
	w.panes[0].tabs = append(w.panes[0].tabs, tabA)
	w.panes[0].activeTabID = tabA.id
	w.panes[0].mode = sftpPaneTabs

	conn := &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}}
	session := Session{
		ID:      202,
		HostID:  202,
		Title:   "Remote SFTP",
		Address: "127.0.0.1:22",
		host:    Host{ID: 202, Label: "Remote SFTP", Address: "127.0.0.1:22", Port: 22, User: "ops", Protocol: protocolSSH},
		conn:    conn,
		phase:   sshconn.PhaseConnected,
	}
	tabB := w.newRemotePaneTab(1, session, false, 202, "/data")
	tabB.boundConn = conn
	tabB.view.openFiles = fsB.open
	tabB.view.worker = sftpclient.NewWorker(fsB.open, func() {})
	t.Cleanup(tabB.view.worker.Close)
	tabB.view.busy = false
	tabB.view.path = "/data"
	tabB.view.sftpFolder.path = "/data"
	w.panes[1].tabs = append(w.panes[1].tabs, tabB)
	w.panes[1].activeTabID = tabB.id
	w.panes[1].mode = sftpPaneTabs
	state.activeSection = sectionSFTP

	if !w.canOpenDirSync() {
		t.Fatal("expected canOpenDirSync() = true for local + SFTP pair")
	}
	w.click(hitSFTPDirSync)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})
	if w.dirSync.compareErr != "" {
		t.Fatalf("unexpected compare error for mixed local/SFTP: %s", w.dirSync.compareErr)
	}
	if w.dirSync.compareResult.RootIdentityVerified {
		t.Fatal("expected RootIdentityVerified=false for mixed local/SFTP")
	}
	if !w.dirSync.deleteExtraBlocked() {
		t.Fatal("expected deleteExtraBlocked()=true for mixed local/SFTP")
	}

	// Clicking Delete extra must stay disabled in UI.
	w.click(hitSFTPDirSyncDeleteExtra)
	if w.dirSync.deleteExtra {
		t.Fatal("deleteExtra must remain false when mixed local/SFTP root disjointness is unverified")
	}

	// Verify deletions and type replacements are non-actionable while regular copy stays enabled.
	for _, item := range w.dirSync.plan {
		if item.Status == sftpclient.DiffMissing && (item.Action != sftpclient.SyncActionNone || item.Selected) {
			t.Fatalf("missing item %q must be non-actionable: %+v", item.RelPath, item)
		}
		if item.TypeMismatch && (item.Action != sftpclient.SyncActionNone || item.Selected) {
			t.Fatalf("type-mismatch item %q must be non-actionable: %+v", item.RelPath, item)
		}
	}
	copyIdx, ok := w.dirSync.indexByRel["from_local.txt"]
	if !ok || w.dirSync.plan[copyIdx].Action != sftpclient.SyncActionCopy || !w.dirSync.plan[copyIdx].Selected {
		t.Fatalf("expected from_local.txt to stay actionable for copy, plan=%+v", w.dirSync.plan)
	}

	// Paint dialog to verify the unverified-roots warning renders cleanly.
	w.paint(&gfx.Canvas{}, gfx.Size{Width: 1200, Height: 800})

	// Run sync: non-destructive copy succeeds, while extra and colliding remote entries survive.
	w.click(hitSFTPDirSyncStart)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.syncing && w.dirSync.syncFinished
	})
	if w.dirSync.syncFailed != 0 || w.dirSync.syncDone != 1 {
		t.Fatalf("expected 1 copy done and 0 failed, got done=%d failed=%d", w.dirSync.syncDone, w.dirSync.syncFailed)
	}
	if got := fsB.nodes["/data/from_local.txt"]; got == nil || string(got.data) != "copy-ok" {
		t.Fatalf("expected from_local.txt copied to remote, got %+v", got)
	}
	if got := fsB.nodes["/data/src/a.txt"]; got == nil || string(got.data) != "source-on-shared-storage" {
		t.Fatalf("/data/src/a.txt was modified: %+v", got)
	}
	if got := fsB.nodes["/data/extra_remote.txt"]; got == nil || string(got.data) != "keep-remote-extra" {
		t.Fatalf("/data/extra_remote.txt was modified: %+v", got)
	}
	if got := fsB.nodes["/data/swap/inside.txt"]; got == nil || string(got.data) != "keep-remote-dir" {
		t.Fatalf("/data/swap/inside.txt was modified: %+v", got)
	}

	// Reverse direction (SFTP -> Local): destructive actions must stay blocked in UI too.
	w.click(hitSFTPDirSyncDirBA)
	waitSFTPWorkspace(t, state, func() bool {
		return !w.dirSync.comparing && w.dirSync.hasCompare
	})
	if !w.dirSync.deleteExtraBlocked() {
		t.Fatal("expected deleteExtraBlocked()=true in SFTP -> Local direction")
	}
	w.click(hitSFTPDirSyncDeleteExtra)
	if w.dirSync.deleteExtra {
		t.Fatal("deleteExtra must stay false in SFTP -> Local direction")
	}
	for _, item := range w.dirSync.plan {
		if item.Action == sftpclient.SyncActionDelete || (item.TypeMismatch && item.Action != sftpclient.SyncActionNone) {
			t.Fatalf("SFTP -> Local scheduled destructive action: %+v", item)
		}
	}
}
