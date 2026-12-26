package sftpclient

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// The SFTP protocol server and the shell share just the test's directory.
// Run the actual tar command, including argument quoting and cleanup.
func archiveTestServer(t *testing.T) (*Worker, string, ArchiveCommand) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX server filesystem and shell")
	}
	for _, tool := range []string{"tar", "gzip", "sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("server fixture requires %s", tool)
		}
	}
	worker, root := newProtocolWorker(t)
	dest := filepath.Join(root, "test ' $HOME")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, cmd string, _ int) ([]byte, error) {
		command := exec.CommandContext(ctx, "sh", "-c", cmd)
		command.Dir = root
		return command.CombinedOutput()
	}
	return worker, dest, run
}

func archiveResult(t *testing.T, worker *Worker, id uint64) Result {
	t.Helper()
	select {
	case result := <-worker.Results():
		if result.TransferID != id {
			t.Fatalf("got task %d, want %d", result.TransferID, id)
		}
		return result
	case <-time.After(10 * time.Second):
		t.Fatal("compressed upload did not settle")
		return Result{}
	}
}

func checkArchiveCleanup(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".motty-upload-") {
			t.Errorf("left staging directory %s", entry.Name())
		}
	}
}

func TestCompressedUploadTreeAndConflict(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	src, dst := t.TempDir(), filepath.Join(parent, "project")
	script := "运行 ' $HOME"
	if err := os.Mkdir(filepath.Join(src, "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(script, filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, script), []byte("first"), 0750); err != nil {
		t.Fatal(err)
	}
	id, ok := worker.QueueCompressedUpload(src, dst, true, run)
	if !ok {
		t.Fatal("folder not queued")
	}
	if result := archiveResult(t, worker, id); result.Err != nil || result.Files != 1 || result.Bytes != 5 {
		t.Fatalf("folder upload: %+v", result)
	}
	if info, err := os.Stat(filepath.Join(dst, "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory: %v", err)
	}
	if link, err := os.Readlink(filepath.Join(dst, "link")); err != nil || link != script {
		t.Fatalf("link %q: %v", link, err)
	}
	target := filepath.Join(dst, script)
	if info, err := os.Stat(target); err != nil || info.Mode().Perm()&0100 == 0 {
		t.Fatalf("executable: %v, %v", info, err)
	}
	if err := os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, script), []byte("second"), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "new"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	for _, policy := range []ExistingPolicy{ExistingSkip, ExistingReplace} {
		id, ok = worker.QueueCompressedUpload(src, dst, true, run)
		if !ok || !errors.Is(archiveResult(t, worker, id).Err, ErrDestinationExists) {
			t.Fatal("missing conflict")
		}
		if !worker.Retry(id, policy) {
			t.Fatal("conflict not retryable")
		}
		result := archiveResult(t, worker, id)
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		want := "second"
		if policy == ExistingSkip {
			want = "first"
			if result.Skipped.Files != 1 || result.Skipped.Bytes != 6 {
				t.Fatalf("skips: %+v", result.Skipped)
			}
		}
		if data, err := os.ReadFile(target); err != nil || string(data) != want {
			t.Fatalf("target %q: %v", data, err)
		}
		if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("mode: %v, %v", info, err)
		}
		if _, err := os.Stat(filepath.Join(dst, "new")); err != nil {
			t.Fatal(err)
		}
		checkArchiveCleanup(t, parent)
	}
}

func TestCompressedUploadFailedExtractionAndRetry(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	src, dst := filepath.Join(t.TempDir(), "file"), filepath.Join(parent, "file")
	if err := os.WriteFile(src, []byte("contents"), 0600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	attempt := 0
	id, ok := worker.QueueCompressedUpload(src, dst, false, func(ctx context.Context, cmd string, limit int) ([]byte, error) {
		if strings.Contains(cmd, "&& tar ") {
			attempt++
			switch attempt {
			case 1:
				return nil, errors.New("tar refused")
			case 2:
				started <- struct{}{}
				<-ctx.Done()
				return nil, ctx.Err()
			}
		}
		return run(ctx, cmd, limit)
	})
	if !ok || !errors.Is(archiveResult(t, worker, id).Err, ErrArchiveUnavailable) {
		t.Fatal("missing tar did not fail")
	}
	checkArchiveCleanup(t, parent)
	if !worker.Retry(id, ExistingResume) {
		t.Fatal("cannot retry")
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("retry did not extract")
	}
	rows := worker.Transfers(nil)
	if len(rows) != 1 || rows[0].ArchiveStage != ArchiveExtracting || rows[0].State != TransferRunning {
		t.Fatalf("tasks: %+v", rows)
	}
	if !worker.CancelTransfer(id) || !errors.Is(archiveResult(t, worker, id).Err, ErrCanceled) {
		t.Fatal("cancel did not stop extraction")
	}
	checkArchiveCleanup(t, parent)
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published after failure: %v", err)
	}
	if !worker.Retry(id, ExistingResume) {
		t.Fatal("cannot retry canceled upload")
	}
	if result := archiveResult(t, worker, id); result.Err != nil || result.Resumed != 0 {
		t.Fatalf("retry: %+v", result)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "contents" {
		t.Fatalf("file %q: %v", data, err)
	}
	checkArchiveCleanup(t, parent)
}

func TestAutomaticCompressedUploadUsesArchiveWhenAvailable(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	src := filepath.Join(t.TempDir(), "project")
	dst := filepath.Join(parent, "project")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("archived"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, ok := worker.QueueCompressedUploadWithFallback(src, dst, true, run)
	if !ok {
		t.Fatal("folder not queued")
	}
	if result := archiveResult(t, worker, id); result.Err != nil {
		t.Fatalf("automatic compressed upload: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "file.txt")); err != nil || string(data) != "archived" {
		t.Fatalf("uploaded file = %q, %v", data, err)
	}
	rows := worker.Transfers(nil)
	if len(rows) != 1 || rows[0].ArchiveStage == 0 {
		t.Fatalf("automatic upload skipped the archive: %+v", rows)
	}
	checkArchiveCleanup(t, parent)
}

func TestAutomaticCompressedUploadFallsBackWhenArchiveIsUnavailable(t *testing.T) {
	worker, parent, _ := archiveTestServer(t)
	src := filepath.Join(t.TempDir(), "project")
	dst := filepath.Join(parent, "project")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "file.txt"), []byte("fallback"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, ok := worker.QueueCompressedUploadWithFallback(src, dst, true, func(context.Context, string, int) ([]byte, error) {
		return nil, errors.New("tar unavailable")
	})
	if !ok {
		t.Fatal("folder not queued")
	}
	if result := archiveResult(t, worker, id); result.Err != nil || result.Files != 1 || result.Bytes != 8 {
		t.Fatalf("fallback upload: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "sub", "file.txt")); err != nil || string(data) != "fallback" {
		t.Fatalf("uploaded file = %q, %v", data, err)
	}
	rows := worker.Transfers(nil)
	if len(rows) != 1 || rows[0].ArchiveStage != 0 || rows[0].ArchiveFallback {
		t.Fatalf("fallback kept archive state: %+v", rows)
	}
	checkArchiveCleanup(t, parent)
}

func TestAutomaticCompressedUploadFallsBackAfterExtractionFailure(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	src := filepath.Join(t.TempDir(), "project")
	dst := filepath.Join(parent, "project")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, ok := worker.QueueCompressedUploadWithFallback(src, dst, true, func(ctx context.Context, cmd string, limit int) ([]byte, error) {
		if strings.Contains(cmd, "&& tar ") {
			return nil, errors.New("tar refused")
		}
		return run(ctx, cmd, limit)
	})
	if !ok {
		t.Fatal("folder not queued")
	}
	if result := archiveResult(t, worker, id); result.Err != nil {
		t.Fatalf("fallback after extraction failure: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "file.txt")); err != nil || string(data) != "contents" {
		t.Fatalf("uploaded file = %q, %v", data, err)
	}
	rows := worker.Transfers(nil)
	if len(rows) != 1 || rows[0].ArchiveStage != 0 {
		t.Fatalf("fallback kept archive stage: %+v", rows)
	}
	checkArchiveCleanup(t, parent)
}

func TestCompressedMergeRejectsDestinationLinkAndRestoresPermissions(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	src, dst, outside := t.TempDir(), filepath.Join(parent, "project"), t.TempDir()
	for _, dir := range []string{filepath.Join(src, "sub"), dst} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "file"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dst, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dst, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dst, 0o700) })
	id, ok := worker.QueueCompressedUpload(src, dst, true, run)
	if !ok || !errors.Is(archiveResult(t, worker, id).Err, ErrDestinationExists) || !worker.Retry(id, ExistingReplace) {
		t.Fatal("could not confirm merge")
	}
	if result := archiveResult(t, worker, id); !errors.Is(result.Err, ErrSymbolicLink) {
		t.Fatalf("merge reached a destination link: %+v", result)
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0o500 {
		t.Fatalf("original permissions not restored: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "file")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wrote through a destination link: %v", err)
	}
	checkArchiveCleanup(t, parent)
}

// An unpacked file is renamed over the one already there, so it needs that file's
// owner as a staged upload does.
func TestCompressedUploadKeepsTheOwnerOfAReplacedFile(t *testing.T) {
	for _, refused := range []bool{false, true} {
		server := newAttrServer(1000, 1000)
		server.folder("/etc", 0o755)
		server.file("/etc/app.conf", "before", 0o640, 4242, 4343)
		server.file("/etc/payload", "after", 0o600, 1000, 1000)
		server.before = func(method, _ string) error {
			if method == "Chown" && refused {
				return sftp.ErrSSHFxPermissionDenied
			}
			return nil
		}
		worker := server.worker(t)
		generation := worker.snapshot()
		remote, err := server.open()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = remote.Close() })
		client := remote.(transferRemote)
		payload, err := client.Lstat("/etc/payload")
		if err != nil {
			t.Fatal(err)
		}
		err = worker.publishArchive(newFileOwners(client), "/etc/app.conf", "/etc/payload", payload, ExistingReplace, generation, 0, new(UploadSkips))
		want := attrNode{0o640, 4242, 4343, "after"}
		if refused {
			want.data = "before"
		}
		if errors.Is(err, errOwnerUnpreserved) != refused || err != nil && !refused {
			t.Errorf("publish error = %v, refused = %v", err, refused)
		}
		if got := server.node("/etc/app.conf"); got != want {
			t.Errorf("refused = %v: file = %+v, want %+v", refused, got, want)
		}
	}
}

// One listing of the folder they were unpacked into covers all files of an archive,
// but each has to be in it with its own owner.
func TestCompressedMergeLooksAtEveryFile(t *testing.T) {
	for _, untold := range []bool{false, true} {
		server := newAttrServer(1000, 1000)
		server.folder("/etc", 0o755)
		server.folder("/payload", 0o700)
		server.ownerless = func(name string, listing bool) bool {
			return !listing || untold && name == "/payload/b"
		}
		var plan []localPlanItem
		for _, name := range []string{"a", "b"} {
			server.file("/etc/"+name, "before", 0o640, 1000, 1000)
			server.file("/payload/"+name, "after", 0o600, 1000, 1000)
			plan = append(plan, localPlanItem{relative: name, info: attrInfo{name, server.node("/payload/" + name)}})
		}
		worker := server.worker(t)
		client, err := server.open()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		err = worker.mergeArchive(client.(transferRemote), request{remote: "/etc", policy: ExistingReplace}, worker.snapshot(),
			"/payload", attrInfo{"payload", server.node("/payload")}, plan, new(UploadSkips))
		if errors.Is(err, errOwnerUnpreserved) != untold || err != nil && !untold {
			t.Errorf("merge error = %v, second file untold = %v", err, untold)
		}
		want := attrNode{0o640, 1000, 1000, "after"}
		if got := server.node("/etc/a"); got != want {
			t.Errorf("untold = %v: first file = %+v, want %+v", untold, got, want)
		}
		if untold {
			want.data = "before"
		} else if server.listings != 2 {
			t.Errorf("the files took %d listings, want one of each folder", server.listings)
		}
		if got := server.node("/etc/b"); got != want {
			t.Errorf("untold = %v: second file = %+v, want %+v", untold, got, want)
		}
	}
}
