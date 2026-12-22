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

type memTransferFile struct {
	remote *memLinkRemote
	path   string
	data   []byte
	offset int64
	flags  int
	closed bool
}

func (f *memTransferFile) Read(p []byte) (int, error) {
	if f.offset >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.offset:])
	f.offset += int64(n)
	return n, nil
}

func (f *memTransferFile) Write(p []byte) (int, error) {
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

func (f *memTransferFile) Seek(offset int64, whence int) (int64, error) {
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

func (f *memTransferFile) Close() error {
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

func (f *memTransferFile) Stat() (os.FileInfo, error) {
	return fakeInfo{name: path.Base(f.path), size: int64(len(f.data)), mode: 0o644}, nil
}

func (f *memTransferFile) Sync() error { return nil }

func (f *memTransferFile) Truncate(size int64) error {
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
	return &memTransferFile{remote: r, path: p, data: data, flags: flags}, nil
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
