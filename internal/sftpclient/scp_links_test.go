package sftpclient

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"motty/internal/scpclient"
)

type scpPipeChannel struct {
	clientIn  *io.PipeReader
	clientOut *io.PipeWriter
	done      chan struct{}
	mu        sync.Mutex
	stderr    string
	waitErr   error
}

func (c *scpPipeChannel) Read(p []byte) (int, error)  { return c.clientIn.Read(p) }
func (c *scpPipeChannel) Write(p []byte) (int, error) { return c.clientOut.Write(p) }
func (c *scpPipeChannel) CloseWrite() error           { return c.clientOut.Close() }
func (c *scpPipeChannel) Wait() error {
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waitErr
}
func (c *scpPipeChannel) Stderr() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stderr
}
func (c *scpPipeChannel) Close() error {
	_ = c.clientOut.CloseWithError(io.ErrClosedPipe)
	_ = c.clientIn.CloseWithError(io.ErrClosedPipe)
	return nil
}

// fakeSCPServer serves real ls listings/stats and real SCP wire-protocol
// downloads over scpclient.Start so SCP transfer tests exercise the full
// scpRemote + scpclient.Client stack.
type fakeSCPServer struct {
	mu       sync.Mutex
	dirs     map[string]os.FileMode
	files    map[string][]byte
	links    map[string]string
	commands []string
	usedRec  bool
}

func newFakeSCPServer() *fakeSCPServer {
	return &fakeSCPServer{
		dirs:  map[string]os.FileMode{"/": os.ModeDir | 0o755},
		files: make(map[string][]byte),
		links: make(map[string]string),
	}
}

func (s *fakeSCPServer) addDir(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p = path.Clean(p)
	for cur := p; cur != "/" && cur != "."; cur = path.Dir(cur) {
		s.dirs[cur] = os.ModeDir | 0o755
	}
	s.dirs["/"] = os.ModeDir | 0o755
}

func (s *fakeSCPServer) addFile(p, content string) {
	p = path.Clean(p)
	s.addDir(path.Dir(p))
	s.mu.Lock()
	s.files[p] = []byte(content)
	s.mu.Unlock()
}

func (s *fakeSCPServer) addLink(p, target string) {
	p = path.Clean(p)
	s.addDir(path.Dir(p))
	s.mu.Lock()
	s.links[p] = target
	s.mu.Unlock()
}

func unquoteSCPArg(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return strings.ReplaceAll(raw[1:len(raw)-1], `'\''`, `'`)
	}
	return raw
}

func extractAfterDoubleDash(cmd string) string {
	first, _, _ := strings.Cut(cmd, " 2>/dev/null || ")
	idx := strings.LastIndex(first, " -- ")
	if idx < 0 {
		return ""
	}
	return unquoteSCPArg(first[idx+4:])
}

func formatLSLine(mode os.FileMode, size int64, name, linkTarget string) string {
	perm := mode.String()
	if mode&os.ModeSymlink != 0 {
		perm = "lrwxrwxrwx"
	} else if mode.IsDir() {
		perm = "drwxr-xr-x"
	} else {
		perm = "-rw-r--r--"
	}
	line := fmt.Sprintf("%s 1 1000 1000 %d 1700000000 %s", perm, size, name)
	if linkTarget != "" {
		line += " -> " + linkTarget
	}
	return line
}

func (s *fakeSCPServer) hasParentRegularFileLocked(p string) bool {
	for cur := path.Dir(p); cur != "/" && cur != "."; cur = path.Dir(cur) {
		if _, ok := s.files[cur]; ok {
			return true
		}
	}
	return false
}

func (s *fakeSCPServer) resolveLocked(p string) (string, string, int64, os.FileMode, error) {
	cur := path.Clean(p)
	seen := map[string]struct{}{}
	for range 32 {
		if s.hasParentRegularFileLocked(cur) {
			return "", "", 0, 0, errors.New("Not a directory")
		}
		if target, ok := s.links[cur]; ok {
			if _, loop := seen[cur]; loop {
				return "", "", 0, 0, errors.New("Too many levels of symbolic links")
			}
			seen[cur] = struct{}{}
			if !path.IsAbs(target) {
				target = path.Join(path.Dir(cur), target)
			}
			cur = path.Clean(target)
			continue
		}
		if mode, ok := s.dirs[cur]; ok {
			return cur, "", 0, mode, nil
		}
		if data, ok := s.files[cur]; ok {
			return cur, "", int64(len(data)), 0o644, nil
		}
		return "", "", 0, 0, errors.New("No such file or directory")
	}
	return "", "", 0, 0, errors.New("Too many levels of symbolic links")
}

func (s *fakeSCPServer) start(command string) (scpclient.Channel, error) {
	s.mu.Lock()
	s.commands = append(s.commands, command)
	if strings.HasPrefix(command, "scp -f -r ") {
		s.usedRec = true
	}
	s.mu.Unlock()

	toClientR, toClientW := io.Pipe()
	fromClientR, fromClientW := io.Pipe()
	ch := &scpPipeChannel{
		clientIn:  toClientR,
		clientOut: fromClientW,
		done:      make(chan struct{}),
	}

	go func() {
		defer close(ch.done)
		defer toClientW.Close()
		defer fromClientR.Close()

		fail := func(msg string) {
			ch.mu.Lock()
			ch.stderr = msg
			ch.waitErr = errors.New("exit status 1")
			ch.mu.Unlock()
		}

		switch {
		case command == "pwd":
			_, _ = io.WriteString(toClientW, "/\n")

		case strings.HasPrefix(command, "LC_ALL=C ls -lAdn "):
			target := path.Clean(extractAfterDoubleDash(command))
			s.mu.Lock()
			if s.hasParentRegularFileLocked(target) {
				s.mu.Unlock()
				fail(fmt.Sprintf("ls: cannot access '%s': Not a directory", target))
				return
			}
			if linkTarget, ok := s.links[target]; ok {
				s.mu.Unlock()
				_, _ = io.WriteString(toClientW, formatLSLine(os.ModeSymlink|0o777, int64(len(linkTarget)), target, linkTarget)+"\n")
				return
			}
			if mode, ok := s.dirs[target]; ok {
				s.mu.Unlock()
				_, _ = io.WriteString(toClientW, formatLSLine(mode, 0, target, "")+"\n")
				return
			}
			if data, ok := s.files[target]; ok {
				s.mu.Unlock()
				_, _ = io.WriteString(toClientW, formatLSLine(0o644, int64(len(data)), target, "")+"\n")
				return
			}
			s.mu.Unlock()
			fail(fmt.Sprintf("ls: cannot access '%s': No such file or directory", target))

		case strings.HasPrefix(command, "LC_ALL=C ls -lAdnL "):
			target := path.Clean(extractAfterDoubleDash(command))
			s.mu.Lock()
			_, _, size, mode, err := s.resolveLocked(target)
			s.mu.Unlock()
			if err != nil {
				fail(fmt.Sprintf("ls: cannot access '%s': %s", target, err.Error()))
				return
			}
			_, _ = io.WriteString(toClientW, formatLSLine(mode, size, target, "")+"\n")

		case strings.HasPrefix(command, "LC_ALL=C ls -lAn "):
			dir := path.Clean(extractAfterDoubleDash(command))
			s.mu.Lock()
			if _, ok := s.dirs[dir]; !ok {
				s.mu.Unlock()
				fail(fmt.Sprintf("ls: cannot access '%s': No such file or directory", dir))
				return
			}
			var lines []string
			for p, mode := range s.dirs {
				if p != dir && path.Dir(p) == dir {
					lines = append(lines, formatLSLine(mode, 0, path.Base(p), ""))
				}
			}
			for p, data := range s.files {
				if path.Dir(p) == dir {
					lines = append(lines, formatLSLine(0o644, int64(len(data)), path.Base(p), ""))
				}
			}
			for p, target := range s.links {
				if path.Dir(p) == dir {
					lines = append(lines, formatLSLine(os.ModeSymlink|0o777, int64(len(target)), path.Base(p), target))
				}
			}
			s.mu.Unlock()
			slices.Sort(lines)
			for _, line := range lines {
				_, _ = io.WriteString(toClientW, line+"\n")
			}

		case strings.HasPrefix(command, "scp -f -p -- "):
			target := path.Clean(extractAfterDoubleDash(command))
			s.mu.Lock()
			data, ok := s.files[target]
			s.mu.Unlock()
			in := bufio.NewReader(fromClientR)
			if b, err := in.ReadByte(); err != nil || b != 0 {
				fail("protocol error waiting for initial ack")
				return
			}
			if !ok {
				_, _ = io.WriteString(toClientW, "\x01scp: "+target+": No such file or directory\n")
				fail("No such file or directory")
				return
			}
			_, _ = fmt.Fprintf(toClientW, "T1700000000 0 1700000000 0\n")
			if b, err := in.ReadByte(); err != nil || b != 0 {
				fail("protocol error after T")
				return
			}
			_, _ = fmt.Fprintf(toClientW, "C0644 %d %s\n", len(data), path.Base(target))
			if b, err := in.ReadByte(); err != nil || b != 0 {
				fail("protocol error after C")
				return
			}
			_, _ = toClientW.Write(data)
			_, _ = toClientW.Write([]byte{0})
			if b, err := in.ReadByte(); err != nil || b != 0 {
				fail("protocol error after data")
				return
			}

		default:
			fail("unsupported test scp command: " + command)
		}
	}()

	return ch, nil
}

func buildSCPSymlinkFixture() *fakeSCPServer {
	srv := newFakeSCPServer()
	srv.addFile("/srv/outside.txt", "outside-data")
	srv.addFile("/srv/shared/sub.txt", "shared-sub")
	srv.addLink("/srv/shared/back-to-app", "/srv/app")
	srv.addFile("/srv/app/plain.txt", "plain-data")
	srv.addLink("/srv/app/file-link.txt", "../outside.txt")
	srv.addLink("/srv/app/dir-link", "/srv/shared")
	srv.addLink("/srv/app/broken-link", "/srv/does-not-exist")
	srv.addLink("/srv/app/notdir-broken", "/srv/outside.txt/child")
	srv.addLink("/srv/app/parent-cycle", "..")
	srv.addLink("/srv/app/self-cycle", "/srv/app/self-cycle")
	return srv
}

func TestSCPDownloadFollowsSymlinksAndSkipsBrokenAndCycles(t *testing.T) {
	srv := buildSCPSymlinkFixture()
	worker := NewWorker(func() (Remote, error) { return NewSCP(srv.start), nil }, nil)
	worker.SetSymlinkMode(SymlinkFollow)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	// 1. Direct file symlink download.
	localFile := filepath.Join(t.TempDir(), "file-link.txt")
	id, queued := worker.QueueDownload("/srv/app/file-link.txt", localFile, false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("SCP direct file symlink download failed: %v", res.Err)
	}
	if got, err := os.ReadFile(localFile); err != nil || string(got) != "outside-data" {
		t.Fatalf("file-link.txt = %q, %v; want outside-data", got, err)
	}

	// 2. Direct directory symlink download.
	localDir := filepath.Join(t.TempDir(), "dir-link")
	id, queued = worker.QueueDownload("/srv/app/dir-link", localDir, true, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("SCP direct dir symlink download failed: %v", res.Err)
	}
	if got, err := os.ReadFile(filepath.Join(localDir, "sub.txt")); err != nil || string(got) != "shared-sub" {
		t.Fatalf("dir-link/sub.txt = %q, %v; want shared-sub", got, err)
	}

	// 3. Direct broken symlink download fails with os.ErrNotExist.
	id, queued = worker.QueueDownload("/srv/app/broken-link", filepath.Join(t.TempDir(), "broken"), false, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, os.ErrNotExist) {
		t.Fatalf("SCP direct broken symlink err = %v, want os.ErrNotExist", res.Err)
	}

	// 4. Direct self-cycle symlink download fails with ErrSymlinkLoop.
	id, queued = worker.QueueDownload("/srv/app/self-cycle", filepath.Join(t.TempDir(), "loop"), false, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, ErrSymlinkLoop) {
		t.Fatalf("SCP direct cycle symlink err = %v, want ErrSymlinkLoop", res.Err)
	}

	// 5. Parent directory download follows nested file/dir links and skips broken/cyclic links.
	localApp := filepath.Join(t.TempDir(), "app")
	id, queued = worker.QueueDownload("/srv/app", localApp, true, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("SCP parent directory Follow download failed: %v", res.Err)
	}
	if srv.usedRec {
		t.Fatalf("SCP folder download must traverse the remote tree rather than invoking scp -f -r")
	}
	if res.Skipped.Files != 5 {
		t.Fatalf("SCP Follow skipped files = %d, want 5 (broken, notdir-broken, parent-cycle, self-cycle, dir-link/back-to-app)", res.Skipped.Files)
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
	for _, omitted := range []string{"broken-link", "notdir-broken", "parent-cycle", "self-cycle", "dir-link/back-to-app"} {
		if _, err := os.Lstat(filepath.Join(localApp, filepath.FromSlash(omitted))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s should have been skipped, lstat err = %v", omitted, err)
		}
	}
	var snap TransferSnapshot
	for _, s := range worker.Transfers(nil) {
		if s.ID == id {
			snap = s
			break
		}
	}
	if snap.Files == nil {
		t.Fatalf("expected TransferFiles on SCP folder download")
	}
	reasons := make(map[string]string)
	for i := range snap.Files.Len() {
		d, ok := snap.Files.At(i)
		if ok && d.State == TransferSkipped {
			reasons[d.Path] = d.Error
		}
	}
	for _, broken := range []string{"broken-link", "notdir-broken"} {
		if !strings.Contains(reasons[broken], ErrSymlinkBroken.Error()) {
			t.Fatalf("%s skip reason = %q, want %q", broken, reasons[broken], ErrSymlinkBroken.Error())
		}
	}
	for _, cyclic := range []string{"parent-cycle", "self-cycle", "dir-link/back-to-app"} {
		if !strings.Contains(reasons[cyclic], ErrSymlinkLoop.Error()) {
			t.Fatalf("%s skip reason = %q, want %q", cyclic, reasons[cyclic], ErrSymlinkLoop.Error())
		}
	}
}

func TestSCPDownloadSkipModeOmitsNestedAndDirectSymlinks(t *testing.T) {
	srv := buildSCPSymlinkFixture()
	worker := NewWorker(func() (Remote, error) { return NewSCP(srv.start), nil }, nil)
	worker.SetSymlinkMode(SymlinkSkip)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	// Direct symlink completes as skipped without writing anything.
	localLink := filepath.Join(t.TempDir(), "file-link.txt")
	id, queued := worker.QueueDownload("/srv/app/file-link.txt", localLink, false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if res.Err != nil || res.Files != 1 || res.Skipped.Files != 1 {
		t.Fatalf("SCP direct skip result = %+v, want nil err with 1 skipped", res)
	}
	if _, err := os.Lstat(localLink); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("skipped direct link should not exist locally: %v", err)
	}

	// Folder download copies only plain.txt and skips every nested symlink.
	localApp := filepath.Join(t.TempDir(), "app")
	id, queued = worker.QueueDownload("/srv/app", localApp, true, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil || res.Skipped.Files != 6 {
		t.Fatalf("SCP folder skip result = %+v, want nil err with 6 skipped", res)
	}
	if srv.usedRec {
		t.Fatalf("SCP folder download must not invoke scp -f -r")
	}
	if got, err := os.ReadFile(filepath.Join(localApp, "plain.txt")); err != nil || string(got) != "plain-data" {
		t.Fatalf("plain.txt = %q, %v; want plain-data", got, err)
	}
	for _, omitted := range []string{"file-link.txt", "dir-link", "broken-link", "notdir-broken", "parent-cycle", "self-cycle"} {
		if _, err := os.Lstat(filepath.Join(localApp, omitted)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s should have been skipped in Skip mode, lstat err = %v", omitted, err)
		}
	}
}

func TestSCPDownloadPreserveModeRecreatesNestedAndDirectLinks(t *testing.T) {
	srv := buildSCPSymlinkFixture()
	worker := NewWorker(func() (Remote, error) { return NewSCP(srv.start), nil }, nil)
	worker.SetSymlinkMode(SymlinkPreserve)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	probeDir := t.TempDir()
	canSymlink := os.Symlink("plain.txt", filepath.Join(probeDir, "probe")) == nil

	// 1. Direct symlink preserve.
	localLink := filepath.Join(t.TempDir(), "file-link.txt")
	id, queued := worker.QueueDownload("/srv/app/file-link.txt", localLink, false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if canSymlink {
		if res.Err != nil {
			t.Fatalf("SCP direct preserve failed: %v", res.Err)
		}
		got, err := os.Readlink(localLink)
		if err != nil || got != "../outside.txt" {
			t.Fatalf("direct readlink = %q, %v; want ../outside.txt", got, err)
		}
	} else if runtime.GOOS == "windows" {
		if !errors.Is(res.Err, ErrSymlinkPrivilege) {
			t.Fatalf("SCP windows direct preserve err = %v, want ErrSymlinkPrivilege", res.Err)
		}
	}

	// 2. Parent directory preserve: creates symlinks (never regular files/dirs)
	// when privileged, or strictly fails with ErrSymlinkPrivilege on Windows without privilege.
	localApp := filepath.Join(t.TempDir(), "app")
	id, queued = worker.QueueDownload("/srv/app", localApp, true, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if srv.usedRec {
		t.Fatalf("SCP folder download must not invoke scp -f -r")
	}
	if canSymlink {
		if res.Err != nil {
			t.Fatalf("SCP folder preserve failed: %v", res.Err)
		}
		if got, err := os.ReadFile(filepath.Join(localApp, "plain.txt")); err != nil || string(got) != "plain-data" {
			t.Fatalf("plain.txt = %q, %v; want plain-data", got, err)
		}
		for name, wantTarget := range map[string]string{
			"file-link.txt": "../outside.txt",
			"dir-link":      "/srv/shared",
			"broken-link":   "/srv/does-not-exist",
			"notdir-broken": "/srv/outside.txt/child",
			"parent-cycle":  "..",
			"self-cycle":    "/srv/app/self-cycle",
		} {
			p := filepath.Join(localApp, name)
			info, err := os.Lstat(p)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("%s should be a symlink, lstat = (%v, %v)", name, info, err)
			}
			gotTarget, err := os.Readlink(p)
			if err != nil || gotTarget != wantTarget {
				t.Fatalf("%s target = %q, %v; want %q", name, gotTarget, err, wantTarget)
			}
		}
	} else if runtime.GOOS == "windows" {
		if !errors.Is(res.Err, ErrSymlinkPrivilege) {
			t.Fatalf("SCP windows folder preserve err = %v, want ErrSymlinkPrivilege", res.Err)
		}
		var snap TransferSnapshot
		for _, s := range worker.Transfers(nil) {
			if s.ID == id {
				snap = s
				break
			}
		}
		if snap.Files == nil {
			t.Fatalf("expected TransferFiles on SCP folder preserve failure")
		}
		foundFailed := false
		for i := range snap.Files.Len() {
			d, ok := snap.Files.At(i)
			if ok && d.State == TransferFailed && strings.Contains(d.Error, ErrSymlinkPrivilege.Error()) {
				foundFailed = true
				break
			}
		}
		if !foundFailed {
			t.Fatalf("expected a TransferFailed link detail with ErrSymlinkPrivilege")
		}
	}
}

func TestSCPDownloadReadsLiveLinkTargetAfterListing(t *testing.T) {
	srv := newFakeSCPServer()
	srv.addFile("/srv/old.txt", "old-content")
	srv.addFile("/srv/new.txt", "new-content")
	srv.addLink("/srv/app/link.txt", "../old.txt")

	remote := NewSCP(srv.start).(*scpRemote)
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	// Populate remote.links cache via a directory listing while link points at old.txt.
	listRes := requireQueuedResult(t, worker.ListNames("/srv/app"), worker, OperationList)
	if listRes.Err != nil {
		t.Fatalf("ListNames failed: %v", listRes.Err)
	}
	remote.mu.Lock()
	cached := remote.links["/srv/app/link.txt"]
	remote.mu.Unlock()
	if cached != "../old.txt" {
		t.Fatalf("expected ReadDir cache to hold ../old.txt, got %q", cached)
	}

	// Mutate the remote link after listing so the cached target is stale.
	srv.addLink("/srv/app/link.txt", "../new.txt")

	// 1. Follow mode must download the live target (new.txt), not the cached old.txt.
	worker.SetSymlinkMode(SymlinkFollow)
	localFollow := filepath.Join(t.TempDir(), "followed.txt")
	id, queued := worker.QueueDownload("/srv/app/link.txt", localFollow, false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("SCP Follow download after link change failed: %v", res.Err)
	}
	if got, err := os.ReadFile(localFollow); err != nil || string(got) != "new-content" {
		t.Fatalf("followed content = %q, %v; want new-content", got, err)
	}

	// 2. Preserve mode must plan and recreate the live target (../new.txt), not
	// the cached ../old.txt.
	worker.SetSymlinkMode(SymlinkPreserve)
	plan, _, err := worker.scanRemote(remote, "/srv/app/link.txt", false, 0, 0, false)
	if err != nil {
		t.Fatalf("scanRemote Preserve after link change failed: %v", err)
	}
	if len(plan) != 1 || plan[0].link != "../new.txt" {
		t.Fatalf("scanRemote Preserve plan = %+v, want link target ../new.txt", plan)
	}

	probeDir := t.TempDir()
	canSymlink := os.Symlink("probe-target", filepath.Join(probeDir, "probe")) == nil
	localPreserve := filepath.Join(t.TempDir(), "preserved.txt")
	id, queued = worker.QueueDownload("/srv/app/link.txt", localPreserve, false, ExistingFail)
	res = queueResult(t, id, queued, worker)
	if canSymlink {
		if res.Err != nil {
			t.Fatalf("SCP Preserve download after link change failed: %v", res.Err)
		}
		if got, err := os.Readlink(localPreserve); err != nil || got != "../new.txt" {
			t.Fatalf("preserved readlink = %q, %v; want ../new.txt", got, err)
		}
	} else if runtime.GOOS == "windows" {
		if !errors.Is(res.Err, ErrSymlinkPrivilege) {
			t.Fatalf("SCP windows preserve err = %v, want ErrSymlinkPrivilege", res.Err)
		}
	}
}

func TestSCPDownloadEnforcesAggregateMaxTotalSizeAcrossFolder(t *testing.T) {
	srv := newFakeSCPServer()
	srv.addFile("/srv/folder/a.txt", "0123456789") // 10 bytes
	srv.addFile("/srv/folder/b.txt", "abcdefghij") // 10 bytes
	srv.addFile("/srv/folder/c.txt", "klmnopqrst") // 10 bytes

	// Each file is 10 bytes (under the 25-byte limit), but the folder totals 30
	// bytes and must fail with scpclient.ErrTooLarge once the shared budget runs out.
	remoteTooSmall := NewSCP(srv.start).(*scpRemote)
	remoteTooSmall.client.SetLimits(scpclient.Limits{MaxTotalSize: 25})
	worker := NewWorker(func() (Remote, error) { return remoteTooSmall, nil }, nil)
	t.Cleanup(func() { worker.Close(); <-worker.Done() })

	localOver := filepath.Join(t.TempDir(), "over")
	id, queued := worker.QueueDownload("/srv/folder", localOver, true, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, scpclient.ErrTooLarge) {
		t.Fatalf("SCP folder download exceeding aggregate MaxTotalSize err = %v, want ErrTooLarge", res.Err)
	}
	if _, err := os.Lstat(filepath.Join(localOver, "c.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("third file exceeding budget should not be written: lstat err = %v", err)
	}

	// With a budget equal to the exact aggregate size (30 bytes), the folder succeeds.
	remoteExact := NewSCP(srv.start).(*scpRemote)
	remoteExact.client.SetLimits(scpclient.Limits{MaxTotalSize: 30})
	workerExact := NewWorker(func() (Remote, error) { return remoteExact, nil }, nil)
	t.Cleanup(func() { workerExact.Close(); <-workerExact.Done() })

	localExact := filepath.Join(t.TempDir(), "exact")
	id, queued = workerExact.QueueDownload("/srv/folder", localExact, true, ExistingFail)
	res = queueResult(t, id, queued, workerExact)
	if res.Err != nil {
		t.Fatalf("SCP folder download within aggregate MaxTotalSize failed: %v", res.Err)
	}
	for name, want := range map[string]string{
		"a.txt": "0123456789",
		"b.txt": "abcdefghij",
		"c.txt": "klmnopqrst",
	} {
		got, err := os.ReadFile(filepath.Join(localExact, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
}
