package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"motty/internal/sftpclient"
)

func TestScopedTransferSymlinkModeDisablesFollow(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want sftpclient.SymlinkMode
	}{
		{name: "empty defaults to preserve", raw: "", want: sftpclient.SymlinkPreserve},
		{name: "follow falls back to preserve", raw: "follow", want: sftpclient.SymlinkPreserve},
		{name: "preserve stays preserve", raw: "preserve", want: sftpclient.SymlinkPreserve},
		{name: "skip stays skip", raw: "skip", want: sftpclient.SymlinkSkip},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statePath := filepath.Join(t.TempDir(), "state.json")
			if err := saveState(statePath, savedState{SFTPSymlinks: tc.raw}); err != nil {
				t.Fatal(err)
			}
			if got := agentTransferSymlinkMode(statePath); got != tc.want {
				t.Fatalf("agentTransferSymlinkMode(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
	if got := scopedTransferSymlinkMode(sftpclient.SymlinkFollow); got != sftpclient.SymlinkPreserve {
		t.Fatalf("scopedTransferSymlinkMode(Follow) = %v, want Preserve", got)
	}
	if got := scopedTransferSymlinkMode(sftpclient.SymlinkSkip); got != sftpclient.SymlinkSkip {
		t.Fatalf("scopedTransferSymlinkMode(Skip) = %v, want Skip", got)
	}
	if got := agentTransferSymlinkMode(""); got != sftpclient.SymlinkPreserve {
		t.Fatalf("agentTransferSymlinkMode(\"\") = %v, want Preserve", got)
	}
}

func waitAgentTestWorker(t *testing.T, worker *sftpclient.Worker, id uint64) sftpclient.Result {
	t.Helper()
	select {
	case res := <-worker.Results():
		if res.TransferID != id {
			t.Fatalf("result transfer = %d, want %d", res.TransferID, id)
		}
		return res
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for transfer result")
		return sftpclient.Result{}
	}
}

func TestScopedAgentUploadPreservesNestedLinksOutsideRoot(t *testing.T) {
	probeDir := t.TempDir()
	if err := os.Symlink("probe-target", filepath.Join(probeDir, "probe")); err != nil {
		t.Skipf("symlinks unsupported on this machine: %v", err)
	}

	root := t.TempDir()
	allowed := filepath.Join(root, "allowed")
	outside := filepath.Join(root, "outside")
	outsideDir := filepath.Join(outside, "extdir")
	localApp := filepath.Join(allowed, "app")
	if err := os.MkdirAll(localApp, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localApp, "plain.txt"), []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "nested.txt"), []byte("outside-dir-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(localApp, "file-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(localApp, "dir-link")); err != nil {
		t.Fatal(err)
	}

	roots, err := validateTransferRoots([]string{allowed})
	if err != nil {
		t.Fatal(err)
	}
	checked, err := resolveTransferPath(roots, localApp, true, true)
	if err != nil {
		t.Fatalf("resolveTransferPath rejected allowed directory: %v", err)
	}

	// Desktop preference requests Follow, but scoped agent transfers must fall
	// back to Preserve so neither file nor directory links outside allowed are read.
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := saveState(statePath, savedState{SFTPSymlinks: "follow"}); err != nil {
		t.Fatal(err)
	}

	remote := &workbenchSFTPRemote{
		cwd:     "/home/test",
		entries: map[string][]os.FileInfo{"/home/test": {}},
		files:   map[string][]byte{},
		links:   map[string]string{},
	}
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return remote, nil }, nil)
	worker.SetParallel(1)
	worker.SetSymlinkMode(agentTransferSymlinkMode(statePath))
	defer func() { worker.Close(); <-worker.Done() }()

	id, queued := worker.QueueUpload(checked, "/home/test/app", true, sftpclient.ExistingFail)
	if !queued {
		t.Fatal("upload was not queued")
	}
	res := waitAgentTestWorker(t, worker, id)
	if res.Err != nil {
		t.Fatalf("scoped upload failed: %v", res.Err)
	}

	remote.mu.Lock()
	defer remote.mu.Unlock()
	if got := string(remote.files["/home/test/app/plain.txt"]); got != "plain" {
		t.Fatalf("plain.txt = %q, want plain", got)
	}
	if _, leaked := remote.files["/home/test/app/file-link"]; leaked {
		t.Fatal("external file symlink target content was uploaded")
	}
	if _, leaked := remote.files["/home/test/app/dir-link/nested.txt"]; leaked {
		t.Fatal("external directory symlink target content was uploaded")
	}
	if target := remote.links["/home/test/app/file-link"]; target != outsideFile {
		t.Fatalf("file-link target = %q, want %q", target, outsideFile)
	}
	if target := remote.links["/home/test/app/dir-link"]; target != outsideDir {
		t.Fatalf("dir-link target = %q, want %q", target, outsideDir)
	}
}

func TestScopedAgentDownloadPreservesNestedLinksOutsideRoot(t *testing.T) {
	probeDir := t.TempDir()
	canSymlink := os.Symlink("probe-target", filepath.Join(probeDir, "probe")) == nil

	allowed := t.TempDir()
	localApp := filepath.Join(allowed, "app")
	roots, err := validateTransferRoots([]string{allowed})
	if err != nil {
		t.Fatal(err)
	}
	checked, err := resolveTransferPath(roots, localApp, false, true)
	if err != nil {
		t.Fatalf("resolveTransferPath rejected allowed download target: %v", err)
	}

	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := saveState(statePath, savedState{SFTPSymlinks: "follow"}); err != nil {
		t.Fatal(err)
	}

	remote := &workbenchSFTPRemote{
		cwd: "/srv",
		entries: map[string][]os.FileInfo{
			"/srv/app": {
				workbenchFileInfo{name: "plain.txt", size: 5, mode: 0o644},
			},
			"/outside": {
				workbenchFileInfo{name: "secret.txt", size: 10, mode: 0o644},
			},
			"/outside/extdir": {
				workbenchFileInfo{name: "nested.txt", size: 12, mode: 0o644},
			},
		},
		files: map[string][]byte{
			"/srv/app/plain.txt":         []byte("plain"),
			"/outside/secret.txt":        []byte("top-secret"),
			"/outside/extdir/nested.txt": []byte("dir-secret!!"),
		},
		links: map[string]string{},
	}
	if err := remote.Symlink("/outside/secret.txt", "/srv/app/file-link"); err != nil {
		t.Fatal(err)
	}
	if err := remote.Symlink("/outside/extdir", "/srv/app/dir-link"); err != nil {
		t.Fatal(err)
	}

	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return remote, nil }, nil)
	worker.SetParallel(1)
	worker.SetSymlinkMode(agentTransferSymlinkMode(statePath))
	defer func() { worker.Close(); <-worker.Done() }()

	id, queued := worker.QueueDownload("/srv/app", checked, true, sftpclient.ExistingFail)
	if !queued {
		t.Fatal("download was not queued")
	}
	res := waitAgentTestWorker(t, worker, id)

	if got, err := os.ReadFile(filepath.Join(localApp, "plain.txt")); err != nil || string(got) != "plain" {
		t.Fatalf("plain.txt = %q, %v; want plain", got, err)
	}
	if !canSymlink {
		if !errors.Is(res.Err, sftpclient.ErrSymlinkPrivilege) {
			t.Fatalf("unprivileged scoped download err = %v, want ErrSymlinkPrivilege", res.Err)
		}
		if _, err := os.Lstat(filepath.Join(localApp, "file-link")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("external file symlink should not have been dereferenced: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(localApp, "dir-link", "nested.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("external directory symlink should not have been traversed: %v", err)
		}
		return
	}
	if res.Err != nil {
		t.Fatalf("scoped download failed: %v", res.Err)
	}
	for name, wantTarget := range map[string]string{
		"file-link": "/outside/secret.txt",
		"dir-link":  "/outside/extdir",
	} {
		p := filepath.Join(localApp, name)
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s should be preserved as a symlink: info=%v err=%v", name, info, err)
		}
		gotTarget, err := os.Readlink(p)
		if err != nil || gotTarget != wantTarget {
			t.Fatalf("%s target = %q, %v; want %q", name, gotTarget, err, wantTarget)
		}
	}
	if _, err := os.Lstat(filepath.Join(localApp, "dir-link", "nested.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("external directory symlink should not have been traversed: %v", err)
	}
}
