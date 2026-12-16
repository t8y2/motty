package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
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
