package sftpclient

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFolderMergeKeepsOldIndexWhenAssetFails(t *testing.T) {
	for _, mode := range []string{"ordinary", "compressed", "bundle"} {
		t.Run(mode, func(t *testing.T) {
			var worker *Worker
			var parent string
			var run ArchiveCommand
			if mode == "ordinary" {
				worker, parent = newProtocolWorker(t)
				// Force walk order so an early index replacement is deterministic.
				worker.latchSerial(worker.generation)
			} else {
				worker, parent, run = archiveTestServer(t)
			}
			local := t.TempDir()
			src, dst := filepath.Join(local, "site"), filepath.Join(parent, "site")
			for _, dir := range []string{src, filepath.Join(dst, "main.js")} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			index := filepath.Join(dst, "index.html")
			extra := filepath.Join(local, "readme")
			for name, body := range map[string]string{
				index: "old", extra: "extra",
				filepath.Join(src, "index.html"): "new",
				filepath.Join(src, "main.js"):    "script",
			} {
				if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var id uint64
			var queued bool
			switch mode {
			case "ordinary":
				id, queued = worker.QueueUpload(src, "site", true, ExistingReplace)
			case "compressed":
				id, queued = worker.QueueCompressedUpload(src, dst, true, run)
			case "bundle":
				id, queued = worker.QueueCompressedUploads([]string{src, extra}, parent, true, run)
			}
			if mode != "ordinary" {
				if result := queueResult(t, id, queued, worker); !errors.Is(result.Err, ErrDestinationExists) {
					t.Fatalf("initial conflict: %v", result.Err)
				}
				queued = worker.Retry(id, ExistingReplace)
			}
			if result := queueResult(t, id, queued, worker); !errors.Is(result.Err, ErrDestinationExists) {
				t.Fatalf("expected file/directory conflict at main.js, got %v", result.Err)
			}
			if data, err := os.ReadFile(index); err != nil || string(data) != "old" {
				t.Fatalf("index after failed merge = %q, %v", data, err)
			}
		})
	}
}

// Check final names when the first write to the staged index begins. A
// concurrent queue with index.html merely sorted last can still get here early.
type siteUploadRemote struct {
	remote
	indexPartial string
}

func (r siteUploadRemote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	if name == r.indexPartial {
		for _, asset := range []string{"site/app.css", "site/main.js"} {
			if _, err := r.Lstat(asset); err != nil {
				return nil, errors.New("index started before " + asset + " was published")
			}
		}
	}
	return r.remote.OpenTransferFile(name, flags)
}

func TestFolderUploadWaitsForAssetsBeforeIndex(t *testing.T) {
	src := t.TempDir()
	for _, name := range []string{"index.html", "main.js", "app.css"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	worker, root := newProtocolWorkerOn(t, nil, func(r remote) Remote {
		return siteUploadRemote{remote: r, indexPartial: remotePartialPath("site/index.html", filepath.Join(src, "index.html"))}
	})
	id, queued := worker.QueueUpload(src, "site", true, ExistingFail)
	if result := queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "site", "index.html")); err != nil || string(data) != "index.html" {
		t.Fatalf("published index = %q, %v", data, err)
	}
	files := snapshotOf(worker, id).Files
	if last, ok := files.At(2); !ok || last.Path != "index.html" || last.State != TransferCompleted {
		t.Fatalf("last transfer detail = %+v", last)
	}
}
