package sftpclient

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"motty/internal/scpclient"
)

func transferFilesByPath(t *testing.T, files *TransferFiles) map[string]TransferFileDetail {
	t.Helper()
	result := make(map[string]TransferFileDetail)
	for i := 0; i < files.Len(); i++ {
		detail, ok := files.At(i)
		if !ok || detail.Path == "" {
			t.Fatalf("missing detail at %d", i)
		}
		if _, duplicated := result[detail.Path]; duplicated {
			t.Fatalf("duplicate file %q", detail.Path)
		}
		result[detail.Path] = detail
	}
	return result
}

func TestDirectoryTransfersReportRelativeFileDetails(t *testing.T) {
	t.Run("SFTP", func(t *testing.T) {
		worker, _ := newProtocolWorker(t)
		checkDirectoryTransferDetails(t, worker)
	})
	t.Run("SCP", func(t *testing.T) {
		sh, err := exec.LookPath("sh")
		if err != nil {
			t.Skip("requires a POSIX shell for the remote commands")
		}
		if _, err := exec.LookPath("scp"); err != nil {
			t.Skip("requires SCP")
		}
		root := t.TempDir()
		remote := NewSCP(func(command string) (scpclient.Channel, error) {
			return startLocalSCPCommand(t, sh, root, command)
		})
		worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
		defer worker.Close()
		checkDirectoryTransferDetails(t, worker)
		t.Run("skip existing root", func(t *testing.T) {
			source := t.TempDir()
			target := filepath.Join(root, "existing")
			if err := os.Mkdir(target, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(source, "missing.txt"), []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			id, queued := worker.QueueUpload(source, "existing", true, ExistingSkip)
			if result := queueResult(t, id, queued, worker); result.Err != nil {
				t.Fatal(result.Err)
			}
			if _, err := os.Stat(filepath.Join(target, "missing.txt")); !os.IsNotExist(err) {
				t.Fatalf("file in skipped target directory: %v", err)
			}
			snapshot := snapshotOf(worker, id)
			item, ok := snapshot.Files.At(0)
			if snapshot.State != TransferCompleted || !ok || item.Path != "missing.txt" || item.State != TransferQueued {
				t.Fatalf("unvisited file in skipped folder: %+v, parent state %v", item, snapshot.State)
			}
		})
	})
}

func checkDirectoryTransferDetails(t *testing.T, worker *Worker) {
	t.Helper()
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	names := []string{"first", "sub/first", "sub/second"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(source, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	checkCompleted := func(id uint64) {
		t.Helper()
		rows := transferFilesByPath(t, snapshotOf(worker, id).Files)
		if len(rows) != len(names) {
			t.Fatalf("directory file details = %v, want %v", rows, names)
		}
		for _, name := range names {
			if rows[name].State != TransferCompleted || rows[name].Error != "" {
				t.Errorf("%s detail = %+v", name, rows[name])
			}
		}
	}
	id, ok := worker.QueueUpload(source, "folder", true, ExistingReplace)
	if result := queueResult(t, id, ok, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	checkCompleted(id)
	dest := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dest, "sub", "second"), 0o700); err != nil {
		t.Fatal(err)
	}
	id, ok = worker.QueueDownload("folder", dest, true, ExistingReplace)
	if result := queueResult(t, id, ok, worker); result.Err == nil {
		t.Fatal("directory in place of file did not fail")
	}
	old := snapshotOf(worker, id).Files
	failed := transferFilesByPath(t, old)["sub/second"]
	if failed.State != TransferFailed || failed.Error == "" {
		t.Fatalf("failed leaf = %+v", failed)
	}
	if err := os.Remove(filepath.Join(dest, "sub", "second")); err != nil {
		t.Fatal(err)
	}
	if !worker.Retry(id, ExistingReplace) {
		t.Fatal("could not retry failed directory")
	}
	if result := waitTransferResult(t, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	checkCompleted(id)
	if snapshotOf(worker, id).Files == old || transferFilesByPath(t, old)["sub/second"] != failed {
		t.Fatal("retry reused or altered previous attempt details")
	}
	for _, direction := range []string{"upload", "download"} {
		if direction == "upload" {
			id, ok = worker.QueueUpload(filepath.Join(source, "first"), "single", false, ExistingReplace)
		} else {
			id, ok = worker.QueueDownload("single", filepath.Join(t.TempDir(), "single"), false, ExistingReplace)
		}
		if result := queueResult(t, id, ok, worker); result.Err != nil {
			t.Fatal(result.Err)
		}
		if snapshotOf(worker, id).Files != nil {
			t.Errorf("single-file %s exposes a folder listing", direction)
		}
	}
}

func TestDirectorySnapshotReadsVisibleFilesWithoutCopyingPlan(t *testing.T) {
	const id = 1
	worker := &Worker{transfers: []transferRecord{{snapshot: TransferSnapshot{ID: id}}}}
	paths := make([]string, maxTransferItems)
	paths[len(paths)-1] = "nested/last"
	files := worker.beginTransferFiles(id, paths)
	files.start(len(paths) - 1)
	files.finish(len(paths)-1, nil)
	snapshots := worker.Transfers(nil)
	allocs := testing.AllocsPerRun(10, func() {
		snapshots = worker.Transfers(snapshots)
		last, ok := snapshots[0].Files.At(len(paths) - 1)
		if !ok || last.Path != "nested/last" || last.State != TransferCompleted {
			t.Fatal("invalid last row", last)
		}
	})
	if allocs != 0 {
		t.Errorf("reading the last visible row allocated %v times", allocs)
	}
	if _, ok := files.At(files.Len()); ok {
		t.Fatal("row beyond the end was visible")
	}
}
