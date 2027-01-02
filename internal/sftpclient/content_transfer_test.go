package sftpclient

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestUploadContentWritesAPickedFile keeps the browser's upload on the
// ordinary transfer path: the bytes the page holds are staged and committed
// like a file with a path, and the transfer names the picked file rather than
// a local path it does not have.
func TestUploadContentWritesAPickedFile(t *testing.T) {
	worker, root := newProtocolWorker(t)
	content := []byte("picked in a browser")
	opened := 0
	id, queued := worker.QueueUploadContent("picked.txt", "picked.txt", int64(len(content)), time.Unix(1_700_000_000, 0), func() (io.ReadCloser, error) {
		opened++
		return io.NopCloser(bytes.NewReader(content)), nil
	}, ExistingFail)
	result := queueResult(t, id, queued, worker)
	if result.Err != nil || result.Files != 1 || result.Bytes != int64(len(content)) {
		t.Fatalf("upload: %+v", result)
	}
	if opened != 1 {
		t.Fatalf("source opened %d times", opened)
	}
	written, err := os.ReadFile(filepath.Join(root, "picked.txt"))
	if err != nil || !bytes.Equal(written, content) {
		t.Fatalf("remote file = %q, %v", written, err)
	}
	snapshot := worker.Transfers(nil)[0]
	if snapshot.Source != "picked.txt" || snapshot.Destination != "picked.txt" || snapshot.BytesDone != int64(len(content)) {
		t.Fatalf("transfer: %+v", snapshot)
	}
}

func TestDownloadToWritesThePagesSink(t *testing.T) {
	worker, root := newProtocolWorker(t)
	content := []byte("the server's answer")
	if err := os.WriteFile(filepath.Join(root, "answer.txt"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	var saved bytes.Buffer
	done := make(chan error, 1)
	id, queued := worker.QueueDownloadTo("answer.txt", &saved, func(err error) { done <- err })
	result := queueResult(t, id, queued, worker)
	if result.Err != nil || result.Bytes != int64(len(content)) {
		t.Fatalf("download: %+v", result)
	}
	if !bytes.Equal(saved.Bytes(), content) {
		t.Fatalf("sink received %q", saved.Bytes())
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sink done: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("sink was not told the transfer ended")
	}
	snapshot := worker.Transfers(nil)[0]
	if snapshot.Source != "answer.txt" || snapshot.Destination != "answer.txt" {
		t.Fatalf("transfer: %+v", snapshot)
	}
}

func TestDownloadToRefusesAFolder(t *testing.T) {
	worker, root := newProtocolWorker(t)
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	var saved bytes.Buffer
	done := make(chan error, 1)
	id, queued := worker.QueueDownloadTo("docs", &saved, func(err error) { done <- err })
	result := queueResult(t, id, queued, worker)
	if result.Err == nil {
		t.Fatalf("folder download succeeded: %+v", result)
	}
	if saved.Len() != 0 {
		t.Fatalf("sink received %q", saved.Bytes())
	}
	select {
	case err := <-done:
		if !errors.Is(err, result.Err) {
			t.Fatalf("sink done = %v, result = %v", err, result.Err)
		}
	case <-time.After(time.Second):
		t.Fatal("sink was not told the transfer failed")
	}
}

// TestUploadContentTreeCreatesTheFolders keeps a browser folder upload
// mirroring the picked folder: the parent folders are created before the file
// is written, and a second file in the same folder finds it in place.
func TestUploadContentTreeCreatesTheFolders(t *testing.T) {
	worker, root := newProtocolWorker(t)
	for _, relative := range []string{"docs/notes/readme.txt", "docs/notes/plan.txt"} {
		content := []byte(relative)
		id, queued := worker.QueueUploadContentTree(filepath.Base(relative), relative, int64(len(content)), time.Unix(1_700_000_000, 0), func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(content)), nil
		}, ExistingFail)
		result := queueResult(t, id, queued, worker)
		if result.Err != nil || result.Files != 1 || result.Bytes != int64(len(content)) {
			t.Fatalf("upload %s: %+v", relative, result)
		}
		written, err := os.ReadFile(filepath.Join(root, relative))
		if err != nil || !bytes.Equal(written, content) {
			t.Fatalf("remote file %s = %q, %v", relative, written, err)
		}
	}
}

// TestZipDownloadPacksAFolderTree keeps a browser folder download in one
// archive: the folder's own name is the top directory, subfolders and empty
// folders survive, and file bytes match the remote files.
func TestZipDownloadPacksAFolderTree(t *testing.T) {
	worker, root := newProtocolWorker(t)
	dir := filepath.Join(root, "docs")
	if err := os.MkdirAll(filepath.Join(dir, "sub", "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(dir, "top.txt"):          "top",
		filepath.Join(dir, "sub", "inner.txt"): "inner",
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var archive bytes.Buffer
	done := make(chan error, 1)
	id, queued := worker.QueueZipDownload("docs", &archive, func(err error) { done <- err })
	result := queueResult(t, id, queued, worker)
	if result.Err != nil || result.Files != 2 || result.Bytes != int64(len("top")+len("inner")) {
		t.Fatalf("zip download: %+v", result)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sink done: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("sink was not told the transfer ended")
	}
	reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatalf("zip archive: %v", err)
	}
	entries := map[string]bool{}
	for _, file := range reader.File {
		entries[file.Name] = true
		if file.FileInfo().IsDir() {
			continue
		}
		want := map[string]string{
			"docs/top.txt":       "top",
			"docs/sub/inner.txt": "inner",
		}[file.Name]
		opened, err := file.Open()
		if err != nil {
			t.Fatalf("open %s: %v", file.Name, err)
		}
		var content bytes.Buffer
		if _, err := io.Copy(&content, opened); err != nil {
			t.Fatalf("read %s: %v", file.Name, err)
		}
		opened.Close()
		if content.String() != want {
			t.Fatalf("%s = %q, want %q", file.Name, content.String(), want)
		}
	}
	for _, want := range []string{"docs/", "docs/sub/", "docs/sub/empty/", "docs/top.txt", "docs/sub/inner.txt"} {
		if !entries[want] {
			t.Fatalf("archive missing %s; entries=%v", want, entries)
		}
	}
}

func TestZipDownloadDecodesShiftJISNames(t *testing.T) {
	for _, test := range []struct {
		name   string
		root   string
		remote string
		entry  string
	}{
		{name: "file", root: "/docs", remote: "/docs/\x95\x5c.txt", entry: "docs/表.txt"},
		{name: "folder", root: "/docs", remote: "/docs/\x95\x5c/top.txt", entry: "docs/表/top.txt"},
		{name: "root", root: "/\x95\x5c", remote: "/\x95\x5c/top.txt", entry: "表/top.txt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			account := newFakeFTP()
			account.dirs[test.root] = true
			account.dirs[path.Dir(test.remote)] = true
			account.files[test.remote] = "contents"
			remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "Shift_JIS")
			worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
			defer worker.Close()
			worker.SetFilenameEncoding("Shift_JIS")
			var archive bytes.Buffer
			done := make(chan error, 1)
			id, queued := worker.QueueZipDownload(test.root, &archive, func(err error) { done <- err })
			result := queueResult(t, id, queued, worker)
			if result.Err != nil || result.Files != 1 || result.Bytes != int64(len("contents")) {
				t.Fatalf("zip download: %+v", result)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("sink done: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("sink was not told the transfer ended")
			}
			reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
			if err != nil {
				t.Fatalf("zip archive: %v", err)
			}
			opened, err := reader.Open(test.entry)
			if err != nil {
				t.Fatalf("open %s: %v", test.entry, err)
			}
			defer opened.Close()
			content, err := io.ReadAll(opened)
			if err != nil || string(content) != "contents" {
				t.Fatalf("%s = %q, %v", test.entry, content, err)
			}
		})
	}
}

func TestZipDownloadRejectsDecodedNameCollisions(t *testing.T) {
	for _, tc := range []struct {
		name      string
		directory bool
	}{
		{name: "two files"},
		{name: "file and directory", directory: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := newFakeFTP()
			account.dirs["/docs"] = true
			account.files["/docs/\x95\x5c"] = "Shift_JIS"
			if tc.directory {
				account.dirs["/docs/表"] = true
			} else {
				account.files["/docs/表"] = "UTF-8"
			}
			remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "Shift_JIS")
			worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
			defer worker.Close()
			worker.SetFilenameEncoding("Shift_JIS")
			var archive bytes.Buffer
			done := make(chan error, 1)
			id, queued := worker.QueueZipDownload("/docs", &archive, func(err error) { done <- err })
			result := queueResult(t, id, queued, worker)
			if result.Err == nil || !strings.Contains(result.Err.Error(), "docs/表") {
				t.Fatalf("expected decoded name conflict, got %+v", result)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("sink was told the transfer succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("sink was not told the transfer ended")
			}
			if archive.Len() != 0 {
				t.Fatalf("wrote %d archive bytes despite name collision", archive.Len())
			}
		})
	}
}
