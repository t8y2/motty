package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

type memLinkTransferFile struct {
	remote *memLinkRemote
	path   string
	data   []byte
	offset int64
	flags  int
	closed bool
}

func (f *memLinkTransferFile) Read(p []byte) (int, error) {
	if f.offset >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.offset:])
	f.offset += int64(n)
	return n, nil
}

func (f *memLinkTransferFile) Write(p []byte) (int, error) {
	end := f.offset + int64(len(p))
	if end > int64(len(f.data)) {
		grown := make([]byte, end)
		copy(grown, f.data)
		f.data = grown
	}
	copy(f.data[f.offset:], p)
	f.offset = end
	return len(p), nil
}

func (f *memLinkTransferFile) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = f.offset + offset
	case io.SeekEnd:
		next = int64(len(f.data)) + offset
	default:
		return 0, os.ErrInvalid
	}
	if next < 0 {
		return 0, os.ErrInvalid
	}
	f.offset = next
	return next, nil
}

func (f *memLinkTransferFile) Close() error {
	if f.closed {
		return nil
	}
	f.closed = true
	if f.flags&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC) != 0 {
		f.remote.mu.Lock()
		f.remote.files[f.path] = slices.Clone(f.data)
		f.remote.mu.Unlock()
	}
	return nil
}

func (f *memLinkTransferFile) Stat() (os.FileInfo, error) {
	return fakeInfo{name: path.Base(f.path), size: int64(len(f.data)), mode: 0o644}, nil
}

func (f *memLinkTransferFile) Sync() error { return nil }

func (f *memLinkTransferFile) Truncate(size int64) error {
	if size < 0 {
		return os.ErrInvalid
	}
	if size <= int64(len(f.data)) {
		f.data = f.data[:size]
		return nil
	}
	grown := make([]byte, size)
	copy(grown, f.data)
	f.data = grown
	return nil
}

type memLinkRemote struct {
	mu    sync.Mutex
	dirs  map[string]os.FileMode
	files map[string][]byte
	links map[string]string
}

func newMemLinkRemote() *memLinkRemote {
	return &memLinkRemote{
		dirs:  map[string]os.FileMode{"/": os.ModeDir | 0o755},
		files: make(map[string][]byte),
		links: make(map[string]string),
	}
}

func (r *memLinkRemote) addDir(p string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p = path.Clean(p)
	for cur := p; cur != "/" && cur != "."; cur = path.Dir(cur) {
		r.dirs[cur] = os.ModeDir | 0o755
	}
	r.dirs["/"] = os.ModeDir | 0o755
}

func (r *memLinkRemote) addFile(p, content string) {
	p = path.Clean(p)
	r.addDir(path.Dir(p))
	r.mu.Lock()
	r.files[p] = []byte(content)
	r.mu.Unlock()
}

func (r *memLinkRemote) addLink(p, target string) {
	p = path.Clean(p)
	r.addDir(path.Dir(p))
	r.mu.Lock()
	r.links[p] = target
	r.mu.Unlock()
}

func (r *memLinkRemote) Getwd() (string, error) { return "/", nil }
func (r *memLinkRemote) Close() error           { return nil }

func (r *memLinkRemote) Lstat(p string) (os.FileInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p = path.Clean(p)
	if target, ok := r.links[p]; ok {
		return fakeInfo{name: path.Base(p), size: int64(len(target)), mode: os.ModeSymlink | 0o777}, nil
	}
	if mode, ok := r.dirs[p]; ok {
		return fakeInfo{name: path.Base(p), mode: mode}, nil
	}
	if data, ok := r.files[p]; ok {
		return fakeInfo{name: path.Base(p), size: int64(len(data)), mode: 0o644}, nil
	}
	return nil, os.ErrNotExist
}

func (r *memLinkRemote) ReadLink(p string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p = path.Clean(p)
	if target, ok := r.links[p]; ok {
		return target, nil
	}
	return "", os.ErrNotExist
}

func (r *memLinkRemote) Symlink(target, link string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	link = path.Clean(link)
	r.links[link] = target
	return nil
}

func (r *memLinkRemote) ReadDir(dir string) ([]os.FileInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	dir = path.Clean(dir)
	if _, ok := r.dirs[dir]; !ok {
		return nil, os.ErrNotExist
	}
	var out []os.FileInfo
	for p, mode := range r.dirs {
		if p != dir && path.Dir(p) == dir {
			out = append(out, fakeInfo{name: path.Base(p), mode: mode})
		}
	}
	for p, data := range r.files {
		if path.Dir(p) == dir {
			out = append(out, fakeInfo{name: path.Base(p), size: int64(len(data)), mode: 0o644})
		}
	}
	for p, target := range r.links {
		if path.Dir(p) == dir {
			out = append(out, fakeInfo{name: path.Base(p), size: int64(len(target)), mode: os.ModeSymlink | 0o777})
		}
	}
	slices.SortFunc(out, func(a, b os.FileInfo) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return out, nil
}

func (r *memLinkRemote) Open(p string) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p = path.Clean(p)
	data, ok := r.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (r *memLinkRemote) OpenTransferFile(p string, flags int) (TransferFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p = path.Clean(p)
	existing, ok := r.files[p]
	if flags&(os.O_CREATE) == 0 && !ok {
		return nil, os.ErrNotExist
	}
	var data []byte
	if ok && flags&os.O_TRUNC == 0 {
		data = slices.Clone(existing)
	}
	if flags&os.O_CREATE != 0 {
		r.files[p] = slices.Clone(data)
	}
	return &memLinkTransferFile{remote: r, path: p, data: data, flags: flags}, nil
}

func (r *memLinkRemote) Mkdir(p string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p = path.Clean(p)
	r.dirs[p] = os.ModeDir | 0o755
	return nil
}

func (r *memLinkRemote) Rename(oldPath, newPath string) error {
	return r.PosixRename(oldPath, newPath)
}

func (r *memLinkRemote) PosixRename(oldPath, newPath string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	oldPath, newPath = path.Clean(oldPath), path.Clean(newPath)
	if data, ok := r.files[oldPath]; ok {
		delete(r.files, oldPath)
		r.files[newPath] = data
		return nil
	}
	return os.ErrNotExist
}

func (r *memLinkRemote) Remove(p string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p = path.Clean(p)
	delete(r.files, p)
	delete(r.links, p)
	delete(r.dirs, p)
	return nil
}

func (r *memLinkRemote) Chmod(p string, mode os.FileMode) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p = path.Clean(p)
	if _, ok := r.dirs[p]; ok {
		r.dirs[p] = os.ModeDir | mode.Perm()
	}
	return nil
}

func TestParseSymlinkMode(t *testing.T) {
	var zero SymlinkMode
	if zero != SymlinkPreserve {
		t.Fatalf("zero SymlinkMode = %v, want SymlinkPreserve", zero)
	}
	for raw, want := range map[string]SymlinkMode{
		"":         SymlinkPreserve,
		"follow":   SymlinkFollow,
		"FOLLOW":   SymlinkFollow,
		"preserve": SymlinkPreserve,
		"PRESERVE": SymlinkPreserve,
		"skip":     SymlinkSkip,
		"unknown":  SymlinkPreserve,
	} {
		if got := ParseSymlinkMode(raw); got != want {
			t.Fatalf("ParseSymlinkMode(%q) = %v, want %v", raw, got, want)
		}
	}
	if SymlinkFollow.String() != "follow" || SymlinkPreserve.String() != "preserve" || SymlinkSkip.String() != "skip" {
		t.Fatalf("unexpected String() values: %q %q %q", SymlinkFollow.String(), SymlinkPreserve.String(), SymlinkSkip.String())
	}
}

func TestDownloadFollowsSymlinkAndParentDirectory(t *testing.T) {
	remote := newMemLinkRemote()
	remote.addFile("/srv/outside.txt", "outside-data")
	remote.addFile("/srv/shared/sub.txt", "shared-sub")
	remote.addFile("/srv/app/plain.txt", "plain-data")
	remote.addLink("/srv/app/file-link.txt", "../outside.txt")
	remote.addLink("/srv/app/dir-link", "/srv/shared")
	remote.addLink("/srv/app/broken-link", "/srv/does-not-exist")
	remote.addLink("/srv/app/loop-link", "..")
	remote.addLink("/srv/self-loop", "/srv/self-loop")

	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	if got := worker.getSymlinkMode(); got != SymlinkPreserve {
		t.Fatalf("default worker symlink mode = %v, want SymlinkPreserve", got)
	}
	worker.SetSymlinkMode(SymlinkFollow)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	// 1. Direct file symlink download.
	localFile := filepath.Join(t.TempDir(), "file-link.txt")
	id, queued := worker.QueueDownload("/srv/app/file-link.txt", localFile, false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("direct file symlink download failed: %v", res.Err)
	}
	if got, err := os.ReadFile(localFile); err != nil || string(got) != "outside-data" {
		t.Fatalf("file-link.txt = %q, %v; want outside-data", got, err)
	}

	// 2. Direct directory symlink download.
	localDir := filepath.Join(t.TempDir(), "dir-link")
	id, queued = worker.QueueDownload("/srv/app/dir-link", localDir, true, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("direct dir symlink download failed: %v", res.Err)
	}
	if got, err := os.ReadFile(filepath.Join(localDir, "sub.txt")); err != nil || string(got) != "shared-sub" {
		t.Fatalf("dir-link/sub.txt = %q, %v; want shared-sub", got, err)
	}

	// 3. Direct broken symlink download fails with os.ErrNotExist.
	id, queued = worker.QueueDownload("/srv/app/broken-link", filepath.Join(t.TempDir(), "broken"), false, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, os.ErrNotExist) {
		t.Fatalf("direct broken symlink err = %v, want os.ErrNotExist", res.Err)
	}

	// 4. Direct self-looping symlink download fails with ErrSymlinkLoop.
	id, queued = worker.QueueDownload("/srv/self-loop", filepath.Join(t.TempDir(), "loop"), false, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, ErrSymlinkLoop) {
		t.Fatalf("direct loop symlink err = %v, want ErrSymlinkLoop", res.Err)
	}

	// 5. Parent directory download follows valid links and skips broken/cyclic links.
	localApp := filepath.Join(t.TempDir(), "app")
	id, queued = worker.QueueDownload("/srv/app", localApp, true, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("parent directory download failed: %v", res.Err)
	}
	if res.Skipped.Files != 2 {
		t.Fatalf("skipped files = %d, want 2 (broken + loop)", res.Skipped.Files)
	}
	for rel, want := range map[string]string{
		"plain.txt":        "plain-data",
		"file-link.txt":    "outside-data",
		"dir-link/sub.txt": "shared-sub",
	} {
		got, err := os.ReadFile(filepath.Join(localApp, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", rel, got, err, want)
		}
	}
	for _, omitted := range []string{"broken-link", "loop-link"} {
		if _, err := os.Lstat(filepath.Join(localApp, omitted)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s should have been skipped, lstat err = %v", omitted, err)
		}
	}
	var appSnap TransferSnapshot
	for _, s := range worker.Transfers(nil) {
		if s.ID == id {
			appSnap = s
			break
		}
	}
	if appSnap.Files == nil {
		t.Fatalf("expected TransferFiles for parent directory download")
	}
	gotReasons := make(map[string]string)
	for i := range appSnap.Files.Len() {
		detail, ok := appSnap.Files.At(i)
		if ok && detail.State == TransferSkipped {
			gotReasons[detail.Path] = detail.Error
		}
	}
	if !strings.Contains(gotReasons["broken-link"], ErrSymlinkBroken.Error()) {
		t.Fatalf("broken-link skip reason = %q, want %q", gotReasons["broken-link"], ErrSymlinkBroken.Error())
	}
	if !strings.Contains(gotReasons["loop-link"], ErrSymlinkLoop.Error()) {
		t.Fatalf("loop-link skip reason = %q, want %q", gotReasons["loop-link"], ErrSymlinkLoop.Error())
	}
}

func TestDownloadSkipsSymlinksInSkipMode(t *testing.T) {
	remote := newMemLinkRemote()
	remote.addFile("/srv/real.txt", "hello")
	remote.addFile("/srv/app/plain.txt", "world")
	remote.addLink("/srv/app/link.txt", "../real.txt")

	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	worker.SetSymlinkMode(SymlinkSkip)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	// Direct symlink completes cleanly as skipped.
	localLink := filepath.Join(t.TempDir(), "link.txt")
	id, queued := worker.QueueDownload("/srv/app/link.txt", localLink, false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if res.Err != nil || res.Files != 1 || res.Skipped.Files != 1 {
		t.Fatalf("direct skip result = %+v, want nil err with 1 skipped", res)
	}
	if _, err := os.Lstat(localLink); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("skipped direct link should not exist locally: %v", err)
	}

	// Parent directory downloads plain file and skips symlink.
	localApp := filepath.Join(t.TempDir(), "app")
	id, queued = worker.QueueDownload("/srv/app", localApp, true, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil || res.Skipped.Files != 1 {
		t.Fatalf("parent dir skip result = %+v, want nil err with 1 skipped", res)
	}
	if got, err := os.ReadFile(filepath.Join(localApp, "plain.txt")); err != nil || string(got) != "world" {
		t.Fatalf("plain.txt = %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(localApp, "link.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("skipped link inside folder should not exist locally: %v", err)
	}
}

func TestDownloadPreserveSymlinksOrReportsPrivilegeError(t *testing.T) {
	remote := newMemLinkRemote()
	remote.addFile("/srv/app/real.txt", "content")
	remote.addLink("/srv/app/link.txt", "real.txt")

	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	worker.SetSymlinkMode(SymlinkPreserve)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	probeDir := t.TempDir()
	canSymlink := os.Symlink("real.txt", filepath.Join(probeDir, "probe")) == nil

	localLink := filepath.Join(t.TempDir(), "link.txt")
	id, queued := worker.QueueDownload("/srv/app/link.txt", localLink, false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if canSymlink {
		if res.Err != nil {
			t.Fatalf("direct preserve download failed: %v", res.Err)
		}
		target, err := os.Readlink(localLink)
		if err != nil || target != "real.txt" {
			t.Fatalf("readlink = %q, %v; want real.txt", target, err)
		}
	} else if runtime.GOOS == "windows" {
		if !errors.Is(res.Err, ErrSymlinkPrivilege) {
			t.Fatalf("windows preserve without privilege err = %v, want ErrSymlinkPrivilege", res.Err)
		}
	}

	// Parent directory download: recreates links when privileged, or strictly
	// fails with ErrSymlinkPrivilege (recording the failing link in TransferFiles)
	// on Windows without symlink privilege.
	localApp := filepath.Join(t.TempDir(), "app")
	id, queued = worker.QueueDownload("/srv/app", localApp, true, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if canSymlink {
		if res.Err != nil {
			t.Fatalf("parent dir preserve download failed: %v", res.Err)
		}
		if got, err := os.ReadFile(filepath.Join(localApp, "real.txt")); err != nil || string(got) != "content" {
			t.Fatalf("real.txt = %q, %v; want content", got, err)
		}
		target, err := os.Readlink(filepath.Join(localApp, "link.txt"))
		if err != nil || target != "real.txt" {
			t.Fatalf("dir link readlink = %q, %v; want real.txt", target, err)
		}
	} else if runtime.GOOS == "windows" {
		if !errors.Is(res.Err, ErrSymlinkPrivilege) {
			t.Fatalf("windows parent dir preserve err = %v, want ErrSymlinkPrivilege", res.Err)
		}
		var snap TransferSnapshot
		for _, s := range worker.Transfers(nil) {
			if s.ID == id {
				snap = s
				break
			}
		}
		if snap.Files == nil {
			t.Fatalf("expected TransferFiles on parent dir download")
		}
		foundFailed := false
		for i := range snap.Files.Len() {
			detail, ok := snap.Files.At(i)
			if ok && detail.Path == "link.txt" {
				foundFailed = detail.State == TransferFailed && strings.Contains(detail.Error, ErrSymlinkPrivilege.Error())
			}
		}
		if !foundFailed {
			t.Fatalf("expected failed link.txt detail with privilege error")
		}
	}
}

func TestRemoteCopyHonorsSymlinkModes(t *testing.T) {
	source := newMemLinkRemote()
	source.addFile("/src/outside.txt", "outside")
	source.addFile("/src/dir/file.txt", "inside")
	source.addLink("/src/dir/link.txt", "../outside.txt")
	source.addLink("/src/dir/broken", "/src/missing")

	// Follow mode: dereferences valid links, skips broken links in folder.
	destFollow := newMemLinkRemote()
	destFollow.addDir("/dst")
	workerFollow := NewWorker(func() (Remote, error) { return destFollow, nil }, nil)
	workerFollow.SetSymlinkMode(SymlinkFollow)
	t.Cleanup(func() { workerFollow.Close(); <-workerFollow.Done() })

	id, queued := workerFollow.QueueRemoteCopy(RemoteCopyRequest{
		Source:      func() (Remote, error) { return source, nil },
		SourceRoot:  "/src/dir",
		Sources:     []string{"/src/dir"},
		Destination: "/dst",
		Recursive:   true,
		Policy:      ExistingFail,
	})
	res := queueResult(t, id, queued, workerFollow)
	if res.Err != nil || res.Skipped.Files != 1 {
		t.Fatalf("remoteCopy Follow result = %+v, want nil err with 1 skipped", res)
	}
	if got := string(destFollow.files["/dst/dir/link.txt"]); got != "outside" {
		t.Fatalf("followed link content = %q, want outside", got)
	}

	// Preserve mode (default): recreates top-level and nested symlinks without
	// calling SetSymlinkMode.
	destPreserve := newMemLinkRemote()
	destPreserve.addDir("/dst")
	workerPreserve := NewWorker(func() (Remote, error) { return destPreserve, nil }, nil)
	t.Cleanup(func() { workerPreserve.Close(); <-workerPreserve.Done() })

	id, queued = workerPreserve.QueueRemoteCopy(RemoteCopyRequest{
		Source:      func() (Remote, error) { return source, nil },
		SourceRoot:  "/src/dir/link.txt",
		Sources:     []string{"/src/dir/link.txt"},
		Destination: "/dst",
		Recursive:   false,
		Policy:      ExistingFail,
	})
	res = queueResult(t, id, queued, workerPreserve)
	if res.Err != nil {
		t.Fatalf("remoteCopy Preserve direct link err = %v", res.Err)
	}
	if got := destPreserve.links["/dst/link.txt"]; got != "../outside.txt" {
		t.Fatalf("preserved top-level link target = %q, want ../outside.txt", got)
	}

	// Skip mode: omits top-level symlink cleanly.
	destSkip := newMemLinkRemote()
	destSkip.addDir("/dst")
	workerSkip := NewWorker(func() (Remote, error) { return destSkip, nil }, nil)
	workerSkip.SetSymlinkMode(SymlinkSkip)
	t.Cleanup(func() { workerSkip.Close(); <-workerSkip.Done() })

	id, queued = workerSkip.QueueRemoteCopy(RemoteCopyRequest{
		Source:      func() (Remote, error) { return source, nil },
		SourceRoot:  "/src/dir/link.txt",
		Sources:     []string{"/src/dir/link.txt"},
		Destination: "/dst",
		Recursive:   false,
		Policy:      ExistingFail,
	})
	res = queueResult(t, id, queued, workerSkip)
	if res.Err != nil || res.Skipped.Files != 1 {
		t.Fatalf("remoteCopy Skip direct link result = %+v, want nil err with 1 skipped", res)
	}
	if _, exists := destSkip.files["/dst/link.txt"]; exists {
		t.Fatalf("skipped link should not copy file content")
	}
	if _, exists := destSkip.links["/dst/link.txt"]; exists {
		t.Fatalf("skipped link should not create link")
	}
}

func TestQueueDownloadToHonorsSymlinkModes(t *testing.T) {
	remote := newMemLinkRemote()
	remote.addFile("/srv/outside.txt", "outside-secret")
	remote.addLink("/srv/app/link.txt", "../outside.txt")
	remote.addLink("/srv/app/broken", "/srv/missing")
	remote.addLink("/srv/app/loop", "/srv/app/loop")

	// 1. Preserve (default): explicit ErrSymbolicLink without opening target or emitting bytes.
	t.Run("preserve rejects without reading target", func(t *testing.T) {
		worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
		t.Cleanup(func() { worker.Close(); <-worker.Done() })
		var saved bytes.Buffer
		done := make(chan error, 1)
		id, queued := worker.QueueDownloadTo("/srv/app/link.txt", &saved, func(err error) { done <- err })
		res := queueResult(t, id, queued, worker)
		if !errors.Is(res.Err, ErrSymbolicLink) {
			t.Fatalf("preserve QueueDownloadTo err = %v, want ErrSymbolicLink", res.Err)
		}
		if saved.Len() != 0 {
			t.Fatalf("preserve sink received %q", saved.Bytes())
		}
		if err := <-done; !errors.Is(err, ErrSymbolicLink) {
			t.Fatalf("preserve sinkDone err = %v, want ErrSymbolicLink", err)
		}
	})

	// 2. Skip: completes cleanly as skipped without opening target or emitting bytes.
	t.Run("skip omits without reading target", func(t *testing.T) {
		worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
		worker.SetSymlinkMode(SymlinkSkip)
		t.Cleanup(func() { worker.Close(); <-worker.Done() })
		var saved bytes.Buffer
		var skippedAtCallback int
		done := make(chan error, 1)
		var id uint64
		var queued bool
		ready := make(chan struct{})
		id, queued = worker.QueueDownloadTo("/srv/app/link.txt", &saved, func(err error) {
			<-ready
			for _, snap := range worker.Transfers(nil) {
				if snap.ID == id {
					skippedAtCallback = snap.Skipped.Files
				}
			}
			done <- err
		})
		close(ready)
		res := queueResult(t, id, queued, worker)
		if res.Err != nil || res.Files != 1 || res.Bytes != 0 || res.Skipped.Files != 1 {
			t.Fatalf("skip QueueDownloadTo = %+v, want nil err, files=1, bytes=0, skipped=1", res)
		}
		if saved.Len() != 0 {
			t.Fatalf("skip sink received %q", saved.Bytes())
		}
		if err := <-done; err != nil {
			t.Fatalf("skip sinkDone err = %v", err)
		}
		if skippedAtCallback != 1 {
			t.Fatalf("snapshot.Skipped.Files inside sinkDone = %d, want 1", skippedAtCallback)
		}
	})

	// 3. Follow: resolves target (including live updates on SCP) and streams target bytes.
	t.Run("follow streams resolved target and detects broken or loop", func(t *testing.T) {
		worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
		worker.SetSymlinkMode(SymlinkFollow)
		t.Cleanup(func() { worker.Close(); <-worker.Done() })

		var saved bytes.Buffer
		done := make(chan error, 1)
		id, queued := worker.QueueDownloadTo("/srv/app/link.txt", &saved, func(err error) { done <- err })
		res := queueResult(t, id, queued, worker)
		if res.Err != nil || saved.String() != "outside-secret" {
			t.Fatalf("follow QueueDownloadTo = %+v, body=%q", res, saved.String())
		}
		if err := <-done; err != nil {
			t.Fatalf("follow sinkDone err = %v", err)
		}

		// Broken link fails with os.ErrNotExist.
		saved.Reset()
		id, queued = worker.QueueDownloadTo("/srv/app/broken", &saved, func(err error) { done <- err })
		res = queueResult(t, id, queued, worker)
		if !errors.Is(res.Err, os.ErrNotExist) || saved.Len() != 0 {
			t.Fatalf("follow broken = %+v, body=%q", res, saved.String())
		}
		<-done

		// Cyclic link fails with ErrSymlinkLoop.
		saved.Reset()
		id, queued = worker.QueueDownloadTo("/srv/app/loop", &saved, func(err error) { done <- err })
		res = queueResult(t, id, queued, worker)
		if !errors.Is(res.Err, ErrSymlinkLoop) || saved.Len() != 0 {
			t.Fatalf("follow loop = %+v, body=%q", res, saved.String())
		}
		<-done
	})

	// 4. Follow over SCP uses live link target even after ReadDir cache was populated.
	t.Run("follow over SCP uses live target after listing", func(t *testing.T) {
		srv := newFakeSCPServer()
		srv.addFile("/srv/old.txt", "old-data")
		srv.addFile("/srv/new.txt", "new-data")
		srv.addLink("/srv/app/link.txt", "../old.txt")
		scp := NewSCP(srv.start)
		worker := NewWorker(func() (Remote, error) { return scp, nil }, nil)
		worker.SetSymlinkMode(SymlinkFollow)
		t.Cleanup(func() { worker.Close(); <-worker.Done() })

		if res := requireQueuedResult(t, worker.ListNames("/srv/app"), worker, OperationList); res.Err != nil {
			t.Fatal(res.Err)
		}
		srv.addLink("/srv/app/link.txt", "../new.txt")

		var saved bytes.Buffer
		done := make(chan error, 1)
		id, queued := worker.QueueDownloadTo("/srv/app/link.txt", &saved, func(err error) { done <- err })
		res := queueResult(t, id, queued, worker)
		if res.Err != nil || saved.String() != "new-data" {
			t.Fatalf("SCP follow QueueDownloadTo = %+v, body=%q; want new-data", res, saved.String())
		}
		if err := <-done; err != nil {
			t.Fatalf("SCP follow sinkDone err = %v", err)
		}
	})
}

func TestQueueZipDownloadTopLevelSymlinkSkip(t *testing.T) {
	remote := newMemLinkRemote()
	remote.addFile("/srv/target/file.txt", "secret")
	remote.addLink("/srv/app-link", "/srv/target")

	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	worker.SetSymlinkMode(SymlinkSkip)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	var saved bytes.Buffer
	var skippedAtCallback int
	done := make(chan error, 1)
	var id uint64
	var queued bool
	ready := make(chan struct{})
	id, queued = worker.QueueZipDownload("/srv/app-link", &saved, func(err error) {
		<-ready
		for _, snap := range worker.Transfers(nil) {
			if snap.ID == id {
				skippedAtCallback = snap.Skipped.Files
			}
		}
		done <- err
	})
	close(ready)
	res := queueResult(t, id, queued, worker)
	if res.Err != nil || res.Files != 1 || res.Bytes != 0 || res.Skipped.Files != 1 {
		t.Fatalf("zip skip result = %+v, want nil err, files=1, bytes=0, skipped=1", res)
	}
	if saved.Len() != 0 {
		t.Fatalf("zip skip wrote %d bytes", saved.Len())
	}
	if err := <-done; err != nil {
		t.Fatalf("zip skip sinkDone err = %v", err)
	}
	if skippedAtCallback != 1 {
		t.Fatalf("snapshot.Skipped.Files inside sinkDone = %d, want 1", skippedAtCallback)
	}
}

type legacyLinkRemote struct {
	fakeRemote
	lstatInfo os.FileInfo
	statInfo  os.FileInfo
	created   map[string][]byte
	opened    []string
	data      map[string][]byte
}

func (r *legacyLinkRemote) Lstat(string) (os.FileInfo, error) { return r.lstatInfo, nil }
func (r *legacyLinkRemote) Stat(string) (os.FileInfo, error)  { return r.statInfo, nil }
func (r *legacyLinkRemote) Open(p string) (io.ReadCloser, error) {
	r.opened = append(r.opened, p)
	return io.NopCloser(bytes.NewReader(r.data[p])), nil
}
func (r *legacyLinkRemote) Create(p string) (io.WriteCloser, error) {
	return &legacyWriteCloser{remote: r, path: p}, nil
}

type legacyWriteCloser struct {
	remote *legacyLinkRemote
	path   string
	buf    bytes.Buffer
}

func (w *legacyWriteCloser) Write(p []byte) (int, error) { return w.buf.Write(p) }
func (w *legacyWriteCloser) Close() error {
	if w.remote.created == nil {
		w.remote.created = map[string][]byte{}
	}
	w.remote.created[w.path] = append([]byte(nil), w.buf.Bytes()...)
	return nil
}

func TestLegacyUploadAndDownloadHonorSymlinkModes(t *testing.T) {
	// Legacy download with Lstat: Skip omits without Open, Preserve rejects without link store.
	t.Run("legacy download", func(t *testing.T) {
		remote := &legacyLinkRemote{
			fakeRemote: fakeRemote{closed: make(chan struct{})},
			lstatInfo:  fakeInfo{name: "link", mode: os.ModeSymlink | 0o777},
			statInfo:   fakeInfo{name: "link", mode: 0o644, size: 6},
			data:       map[string][]byte{"/link": []byte("secret")},
		}
		// Skip
		worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
		worker.SetSymlinkMode(SymlinkSkip)
		t.Cleanup(func() { worker.Close(); <-worker.Done() })
		dst := filepath.Join(t.TempDir(), "out")
		id, queued := worker.QueueDownload("/link", dst, false, ExistingReplace)
		res := queueResult(t, id, queued, worker)
		if res.Err != nil || res.Skipped.Files != 1 || len(remote.opened) != 0 {
			t.Fatalf("legacy download skip = %+v, opened=%v", res, remote.opened)
		}
		// Preserve without ReadLink/Symlink returns ErrSymbolicLink
		worker.SetSymlinkMode(SymlinkPreserve)
		id, queued = worker.QueueDownload("/link", dst, false, ExistingReplace)
		res = queueResult(t, id, queued, worker)
		if !errors.Is(res.Err, ErrSymbolicLink) || len(remote.opened) != 0 {
			t.Fatalf("legacy download preserve = %+v, opened=%v", res, remote.opened)
		}
	})

	// Legacy upload with local symlink.
	t.Run("legacy upload", func(t *testing.T) {
		requireSymlinkSupport(t)
		dir := t.TempDir()
		realFile := filepath.Join(dir, "real.txt")
		if err := os.WriteFile(realFile, []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(realFile, link); err != nil {
			t.Fatal(err)
		}
		remote := &legacyLinkRemote{fakeRemote: fakeRemote{closed: make(chan struct{})}}
		worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
		t.Cleanup(func() { worker.Close(); <-worker.Done() })

		// Preserve fails with ErrSymbolicLink without uploading target.
		id, queued := worker.QueueUpload(link, "/link.txt", false, ExistingReplace)
		res := queueResult(t, id, queued, worker)
		if !errors.Is(res.Err, ErrSymbolicLink) || len(remote.created) != 0 {
			t.Fatalf("legacy upload preserve = %+v, created=%v", res, remote.created)
		}
		// Skip omits without uploading target.
		worker.SetSymlinkMode(SymlinkSkip)
		id, queued = worker.QueueUpload(link, "/link.txt", false, ExistingReplace)
		res = queueResult(t, id, queued, worker)
		if res.Err != nil || res.Skipped.Files != 1 || len(remote.created) != 0 {
			t.Fatalf("legacy upload skip = %+v, created=%v", res, remote.created)
		}
		// Follow resolves and uploads target bytes.
		worker.SetSymlinkMode(SymlinkFollow)
		id, queued = worker.QueueUpload(link, "/link.txt", false, ExistingReplace)
		res = queueResult(t, id, queued, worker)
		if res.Err != nil || string(remote.created["/link.txt"]) != "hello" {
			t.Fatalf("legacy upload follow = %+v, created=%q", res, remote.created["/link.txt"])
		}
	})
}
