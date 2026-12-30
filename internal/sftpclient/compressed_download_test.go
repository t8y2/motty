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
	"strings"
	"testing"
	"time"
)

func TestCompressedDownloadTree(t *testing.T) {
	worker, src, run := archiveTestServer(t)
	name := "-中文 ' $HOME"
	file := filepath.Join(src, name)
	if err := os.WriteFile(file, []byte("contents"), 0o751); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(src, "copy")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(name, filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, "empty"), 0o555); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dst := filepath.Join(parent, "saved")
	if err := os.Mkdir(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, name), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, ok := worker.QueueCompressedDownload(src, dst, true, ExistingReplace, nil, run)
	if !ok {
		t.Fatal("not queued")
	}
	result := archiveResult(t, worker, id)
	if result.Err != nil || result.Files != 2 || result.Bytes != 16 {
		t.Fatalf("result: %+v", result)
	}
	for _, n := range []string{name, "copy"} {
		if data, err := os.ReadFile(filepath.Join(dst, n)); err != nil || string(data) != "contents" {
			t.Fatalf("file %q: %q, %v", n, data, err)
		}
	}
	if info, err := os.Stat(filepath.Join(dst, name)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("overwritten permissions: %v, %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(dst, "copy")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("executable: %v, %v", info, err)
	}
	if target, err := os.Readlink(filepath.Join(dst, "link")); err != nil || target != name {
		t.Fatalf("link %q: %v", target, err)
	}
	if info, err := os.Stat(filepath.Join(dst, "empty")); err != nil || !info.IsDir() || info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("empty folder: %v, %v", info, err)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 {
		t.Fatalf("staging leak: %v %v", entries, err)
	}
}

func TestCompressedDownloadVerbosePacking(t *testing.T) {
	worker, src, run := archiveTestServer(t)
	dst := filepath.Join(t.TempDir(), "saved")
	const count = 128
	for i := range count {
		name := fmt.Sprintf("document-%03d-with-a-long-name.txt", i)
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The packing command uses env to launch tar. Put a verbose tar on PATH
	// and send the listing to stdout even on systems where tar uses stderr.
	tarPath, err := exec.LookPath("tar")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tar"), []byte("#!/bin/sh\nexec \"$TEST_TAR\" -v \"$@\" 2>&1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_TAR", tarPath)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	verbose := func(ctx context.Context, cmd string, limit int) ([]byte, error) {
		out, err := run(ctx, cmd, limit)
		if err == nil && len(out) > limit {
			return nil, fmt.Errorf("command output exceeds %d bytes", limit)
		}
		return out, err
	}
	id, ok := worker.QueueCompressedDownload(src, dst, true, ExistingFail, nil, verbose)
	if !ok {
		t.Fatal("folder not queued")
	}
	if result := archiveResult(t, worker, id); result.Err != nil || result.Files != count {
		t.Fatalf("verbose packing: %+v", result)
	}
	for i := range count {
		name := fmt.Sprintf("document-%03d-with-a-long-name.txt", i)
		if data, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(data) != name {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
}

func TestCompressedDownloadRechecksPickedFile(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	src := filepath.Join(parent, "notes")
	dst := filepath.Join(t.TempDir(), "saved")
	for _, name := range []string{src, dst} {
		if err := os.WriteFile(name, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	target, err := CaptureDownloadTarget(dst, info)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := worker.QueueCompressedDownload(src, dst, false, ExistingReplace, target, func(ctx context.Context, cmd string, limit int) ([]byte, error) {
		if strings.Contains(cmd, "tar -czf") {
			if err := os.WriteFile(dst, []byte("changed"), 0o600); err != nil {
				return nil, err
			}
		}
		return run(ctx, cmd, limit)
	})
	if !ok {
		t.Fatal("not queued")
	}
	result := archiveResult(t, worker, id)
	if DestinationConflictOf(result.Err) != DestinationChanged {
		t.Fatalf("conflict: %+v", result)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "changed" {
		t.Fatalf("changed file lost: %q %v", data, err)
	}
}

func TestCompressedDownloadRejectsUnexpectedArchiveContents(t *testing.T) {
	const base = "project"
	for _, tc := range []struct {
		name    string
		headers []tar.Header
		corrupt bool
	}{
		{"escape", []tar.Header{{Name: "../other"}}, false},
		{"absolute", []tar.Header{{Name: "/project"}}, false},
		{"duplicate", []tar.Header{{Name: base}, {Name: base}}, false},
		{"symlink", []tar.Header{{Name: base, Typeflag: tar.TypeSymlink, Linkname: "../other"}}, false},
		{"hardlink", []tar.Header{{Name: base, Typeflag: tar.TypeLink, Linkname: "../other"}}, false},
		{"missing", nil, false},
		{"checksum", []tar.Header{{Name: base}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var data bytes.Buffer
			gz := gzip.NewWriter(&data)
			tw := tar.NewWriter(gz)
			for _, header := range tc.headers {
				if err := tw.WriteHeader(&header); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.corrupt {
				data.Bytes()[data.Len()-8] ^= 1
			}
			archive := filepath.Join(t.TempDir(), "download.tar.gz")
			if err := os.WriteFile(archive, data.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			files, err := unpackDownloadArchive(archive, base, []remotePlanItem{{relative: "."}}, func() bool { return true })
			if files != nil || (!errors.Is(err, ErrArchiveMismatch) && !errors.Is(err, gzip.ErrChecksum) && !errors.Is(err, tar.ErrInsecurePath)) {
				t.Fatalf("unexpected result: %v %v", files, err)
			}
		})
	}
}

func TestCompressedDownloadCancelAndRetry(t *testing.T) {
	worker, parent, run := archiveTestServer(t)
	src := filepath.Join(parent, "source")
	dst := filepath.Join(t.TempDir(), "copy")
	if err := os.WriteFile(src, []byte("contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	attempt := 0
	id, ok := worker.QueueCompressedDownload(src, dst, false, ExistingFail, nil, func(ctx context.Context, cmd string, limit int) ([]byte, error) {
		if strings.Contains(cmd, "tar -czf") {
			attempt++
			if attempt == 1 {
				close(started)
				<-ctx.Done()
				return nil, ctx.Err()
			}
		}
		return run(ctx, cmd, limit)
	})
	if !ok {
		t.Fatal("not queued")
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("did not start packing")
	}
	if !worker.CancelTransfer(id) || !errors.Is(archiveResult(t, worker, id).Err, ErrCanceled) {
		t.Fatal("cancel did not stop remote packing")
	}
	if names, err := os.ReadDir(filepath.Dir(dst)); err != nil || len(names) != 0 {
		t.Fatalf("canceled transfer left %v, %v", names, err)
	}
	if !worker.Retry(id, ExistingResume) {
		t.Fatal("cannot retry")
	}
	if result := archiveResult(t, worker, id); result.Err != nil || result.Resumed != 0 {
		t.Fatalf("retry: %+v", result)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "contents" {
		t.Fatalf("retried file %q: %v", data, err)
	}
	if rows := worker.Transfers(nil); len(rows) != 1 || rows[0].ArchiveStage == 0 || rows[0].State != TransferCompleted {
		t.Fatalf("expected one compressed transfer: %+v", rows)
	}
}
