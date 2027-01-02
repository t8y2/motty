package sftpclient

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

func TestCompressedUploadArchivePermissions(t *testing.T) {
	src := t.TempDir()
	dir := filepath.Join(src, "assets")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "app.js")
	if err := os.WriteFile(file, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	// Override the test process's umask so Unix modes also exercise group write.
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o666); err != nil {
		t.Fatal(err)
	}
	_, plan, err := planLocal(src, true)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	root := &tar.Header{Name: "payload", Typeflag: tar.TypeDir, Mode: 0o777}
	if err := new(Worker).packUpload(&buf, root, plan, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	want := []int64{0o777, 0o777, 0o666}
	for _, mode := range want {
		h, err := tr.Next()
		if err != nil {
			t.Fatal(err)
		}
		if h.Mode != mode {
			t.Errorf("%s: mode %#o, want %#o", h.Name, h.Mode, mode)
		}
	}
}

func TestCompressedUploadWithoutLocalModesUsesRemoteUmask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX server filesystem and shell")
	}
	for _, tool := range []string{"tar", "gzip", "sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("server fixture requires %s", tool)
		}
	}
	source := t.TempDir()
	file := filepath.Join(source, "app.js")
	if err := os.WriteFile(file, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o666); err != nil {
		t.Fatal(err)
	}
	_, plan, err := planLocal(source, true)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	root := &tar.Header{Name: "payload", Typeflag: tar.TypeDir, Mode: 0o777}
	if err := new(Worker).packUpload(&archive, root, plan, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	for _, mask := range []struct {
		name string
		dir  os.FileMode
		file os.FileMode
	}{
		{"0002", 0o775, 0o664},
		{"0077", 0o700, 0o600},
	} {
		t.Run(mask.name, func(t *testing.T) {
			stage := t.TempDir()
			if err := os.WriteFile(filepath.Join(stage, "upload.tar.gz"), archive.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			command := exec.Command("sh", "-c", "umask "+mask.name+" && "+archiveExtractCommand(".", false, true))
			command.Dir = stage
			if out, err := command.CombinedOutput(); err != nil {
				t.Fatalf("extract: %v: %s", err, out)
			}
			for path, want := range map[string]os.FileMode{"payload": mask.dir, "payload/app.js": mask.file} {
				info, err := os.Stat(filepath.Join(stage, path))
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != want {
					t.Errorf("%s: mode %#o, want %#o", path, got, want)
				}
			}
		})
	}
}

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

func TestCompressedUploadVerboseExtraction(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	src, dst := t.TempDir(), filepath.Join(parent, "project")
	const count = 256
	for i := range count {
		name := fmt.Sprintf("file-%03d", i)
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	// A server may run verbose tar (e.g. TAR_OPTIONS=-v). Put the listing
	// on stdout even on systems where tar normally writes it to stderr.
	verbose := func(ctx context.Context, cmd string, limit int) ([]byte, error) {
		out, err := run(ctx, `tar() { command tar -v "$@" 2>&1; }; `+cmd, limit)
		if err == nil && len(out) > limit {
			return nil, fmt.Errorf("command output exceeds %d bytes", limit)
		}
		return out, err
	}
	id, ok := worker.QueueCompressedUpload(src, dst, true, verbose)
	if !ok {
		t.Fatal("folder not queued")
	}
	if result := archiveResult(t, worker, id); result.Err != nil || result.Files != count {
		t.Fatalf("verbose extraction: %+v", result)
	}
	for i := range count {
		name := fmt.Sprintf("file-%03d", i)
		if data, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(data) != name {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
	checkArchiveCleanup(t, parent)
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

func TestCompressedUploadBundlePacksOneArchive(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	dest := filepath.Join(parent, "target")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	first := filepath.Join(src, "a ' $HOME.txt")
	if err := os.WriteFile(first, []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(src, "dir with space")
	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "sub", "nested.txt"), []byte("nested"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub/nested.txt", filepath.Join(folder, "link")); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(src, "b.txt")
	if err := os.WriteFile(second, []byte("beta"), 0o600); err != nil {
		t.Fatal(err)
	}
	extracts := 0
	tracked := func(ctx context.Context, cmd string, limit int) ([]byte, error) {
		if strings.Contains(cmd, "&& tar ") {
			extracts++
		}
		return run(ctx, cmd, limit)
	}
	sources := []string{first, folder, second}
	id, ok := worker.QueueCompressedUploads(sources, dest, true, tracked)
	if !ok {
		t.Fatal("bundle not queued")
	}
	result := archiveResult(t, worker, id)
	if result.Err != nil || result.Files != 3 || result.Bytes != 15 {
		t.Fatalf("bundle upload: %+v", result)
	}
	if extracts != 1 {
		t.Fatalf("extractions = %d, want one archive", extracts)
	}
	rows := worker.Transfers(nil)
	if len(rows) != 1 || rows[0].ArchiveStage == 0 || rows[0].Archive == nil || !slices.Equal(rows[0].Archive.Sources, sources) {
		t.Fatalf("transfer rows: %+v", rows)
	}
	for name, want := range map[string]string{
		"a ' $HOME.txt":                 "alpha",
		"b.txt":                         "beta",
		"dir with space/sub/nested.txt": "nested",
	} {
		data, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil || string(data) != want {
			t.Fatalf("file %q = %q, %v", name, data, err)
		}
	}
	if target, err := os.Readlink(filepath.Join(dest, "dir with space", "link")); err != nil || target != "sub/nested.txt" {
		t.Fatalf("link %q: %v", target, err)
	}
	if info, err := os.Stat(filepath.Join(dest, "b.txt")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v, %v", info, err)
	}
	checkArchiveCleanup(t, parent)
}

func TestCompressedUploadBundleConflictPolicies(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	dest := filepath.Join(parent, "out")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "a.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	a := filepath.Join(src, "a.txt")
	if err := os.WriteFile(a, []byte("new-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := filepath.Join(src, "b.txt")
	if err := os.WriteFile(b, []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, ok := worker.QueueCompressedUploads([]string{a, b}, dest, false, run)
	if !ok || !errors.Is(archiveResult(t, worker, id).Err, ErrDestinationExists) {
		t.Fatal("missing conflict")
	}
	rows := worker.Transfers(nil)
	if len(rows) != 1 || rows[0].ConflictPath != filepath.Join(dest, "a.txt") || rows[0].UploadConflict == nil ||
		rows[0].UploadConflict.LocalSize != 11 || rows[0].UploadConflict.RemoteSize != 3 {
		t.Fatalf("conflict attribution: %+v", rows)
	}
	if _, err := os.Stat(filepath.Join(dest, "b.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("conflict published another selection first: %v", err)
	}
	if !worker.Retry(id, ExistingSkip) {
		t.Fatal("conflict not retryable")
	}
	result := archiveResult(t, worker, id)
	if result.Err != nil || result.Skipped.Files != 1 || result.Skipped.Bytes != 11 {
		t.Fatalf("skip retry: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(data) != "old" {
		t.Fatalf("skipped file changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "b.txt")); err != nil || string(data) != "fresh" {
		t.Fatalf("fresh file missing: %q, %v", data, err)
	}
	// A reconnect keeps the agreed skip decision and the selected roots.
	snapshot := worker.Transfers(nil)[0]
	continued, ok := worker.ContinueCompressedUpload(snapshot, run)
	if !ok {
		t.Fatal("bundle not continued")
	}
	result = archiveResult(t, worker, continued)
	if result.Err != nil || result.Skipped.Files != 2 {
		t.Fatalf("continued bundle: %+v", result)
	}
	if err := os.WriteFile(filepath.Join(dest, "a.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "b.txt")); err != nil {
		t.Fatal(err)
	}
	id, ok = worker.QueueCompressedUploads([]string{a, b}, dest, false, run)
	if !ok || !errors.Is(archiveResult(t, worker, id).Err, ErrDestinationExists) || !worker.Retry(id, ExistingReplace) {
		t.Fatal("replace not offered")
	}
	if result := archiveResult(t, worker, id); result.Err != nil {
		t.Fatalf("replace retry: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(data) != "new-content" {
		t.Fatalf("replaced file: %q, %v", data, err)
	}
	checkArchiveCleanup(t, parent)
}

func TestCompressedUploadBundleKeepBoth(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	dest := filepath.Join(parent, "out")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "a.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	a := filepath.Join(src, "a.txt")
	if err := os.WriteFile(a, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := filepath.Join(src, "b.txt")
	if err := os.WriteFile(b, []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, ok := worker.QueueCompressedUploads([]string{a, b}, dest, false, run)
	if !ok || !errors.Is(archiveResult(t, worker, id).Err, ErrDestinationExists) || !worker.Retry(id, ExistingKeepBoth) {
		t.Fatal("keep both not offered")
	}
	if result := archiveResult(t, worker, id); result.Err != nil {
		t.Fatalf("keep both retry: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(data) != "old" {
		t.Fatalf("original changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "a (1).txt")); err != nil || string(data) != "new" {
		t.Fatalf("numbered copy: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "b.txt")); err != nil || string(data) != "fresh" {
		t.Fatalf("fresh file: %q, %v", data, err)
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

// Several selected items go up in one archive, and every file in it still needs the owner
// of the one it replaces. The server tells an owner in listings only. The first file that
// cannot be seen to have the right one ends the upload: those before it are published by
// then, and nothing after it is.
func TestCompressedUploadBundleKeepsOwners(t *testing.T) {
	files := []struct {
		name     string
		uid, gid uint32
	}{{"a", 1001, 2001}, {"b", 1002, 2002}, {"c", 0, 0}, {"site/d", 1003, 2003}, {"site/e", 0, 0}}
	for name, test := range map[string]struct {
		policy   ExistingPolicy
		untold   string // the unpacked file whose owner the server does not tell
		answer   error  // what it says to a change of owner
		replaced int    // how many of the files, in their order
		changes  string
		listings int
	}{
		"every owner told":                 {ExistingReplace, "", nil, 5, "1001:2001 1002:2002 1003:2003", 7},
		"selected file not told":           {ExistingReplace, "c", nil, 2, "1001:2001 1002:2002 0:0", 5},
		"file in a merged folder not told": {ExistingReplace, "site/e", nil, 4, "1001:2001 1002:2002 1003:2003 0:0", 8},
		"changes ignored":                  {ExistingReplace, "", errIgnored, 0, "1001:2001", 3},
		"files skipped":                    {ExistingSkip, "", nil, 0, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			source, server := t.TempDir(), newAttrServer(0, 0)
			server.folder("/etc", 0o755)
			server.folder("/etc/site", 0o500)
			if err := os.Mkdir(filepath.Join(source, "site"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, file := range files {
				server.file("/etc/"+file.name, "before", 0o640, file.uid, file.gid)
				if err := os.WriteFile(filepath.Join(source, file.name), []byte("after"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			server.ownerless = func(name string, listing bool) bool {
				return !listing || strings.HasSuffix(name, "/payload/"+test.untold)
			}
			server.before = func(method, _ string) error {
				if method == "Chown" {
					return test.answer
				}
				return nil
			}
			worker := server.worker(t)
			var selected []string
			for _, root := range []string{"a", "b", "c", "site"} {
				selected = append(selected, filepath.Join(source, root))
			}
			id, ok := worker.queueCompressedUploads(selected, "/etc", true, test.policy, server.shell)
			if !ok {
				t.Fatal("bundle not queued")
			}
			result := archiveResult(t, worker, id)

			failed := test.untold != "" || test.answer != nil
			if errors.Is(result.Err, errOwnerUnpreserved) != failed || result.Err != nil && !failed {
				t.Errorf("upload error = %v, want an unknown owner = %v", result.Err, failed)
			}
			for index, file := range files {
				want := attrNode{0o640, file.uid, file.gid, "before"}
				if index < test.replaced {
					want.data = "after"
				}
				if got := server.node("/etc/" + file.name); got != want {
					t.Errorf("%s = %+v, want %+v", file.name, got, want)
				}
			}
			if got := strings.Join(server.chowns, " "); got != test.changes {
				t.Errorf("owner changes = %q, want %q", got, test.changes)
			}
			if server.listings != test.listings {
				t.Errorf("the files took %d listings, want %d", server.listings, test.listings)
			}
			if got := server.node("/etc/site").mode; got != os.ModeDir|0o500 {
				t.Errorf("merged folder is left with %v", got)
			}
			if left := server.children("/"); len(left) != 1 {
				t.Errorf("the staging folder was left behind: %v", left)
			}
		})
	}
}
