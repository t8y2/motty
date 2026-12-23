package sftpclient

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"motty/internal/scpclient"
)

var (
	ErrArchivePacking  = errors.New("sftp: remote tar.gz creation unavailable")
	ErrArchiveMismatch = errors.New("sftp: archive does not match the selected files")
)

// QueueCompressedDownload keeps the same local destination and overwrite
// decision as the picker. Only the wire representation changes.
func (worker *Worker) QueueCompressedDownload(remote, local string, recursive bool, policy ExistingPolicy, target *DownloadTarget, run ArchiveCommand) (uint64, bool) {
	if run == nil || local == "" || !path.IsAbs(remote) || path.Clean(remote) != remote || remote == "/" {
		return 0, false
	}
	return worker.enqueueTransfer(request{operation: OperationDownload, remote: remote, local: local,
		recursive: recursive, policy: policy, downloadTarget: target, archiveCommand: run})
}

func (worker *Worker) ContinueCompressedDownload(snapshot TransferSnapshot, run ArchiveCommand) (uint64, bool) {
	if snapshot.Operation != OperationDownload || snapshot.ArchiveStage == 0 {
		return 0, false
	}
	return worker.QueueCompressedDownload(snapshot.Source, snapshot.Destination, snapshot.Recursive,
		archiveDownloadRetry(snapshot.downloadTarget), snapshot.downloadTarget, run)
}

// A new archive has no resumable prefix. Keep a confirmed Save As target
// bound to its identity, and ask again before any other replacement.
func archiveDownloadRetry(target *DownloadTarget) ExistingPolicy {
	if target != nil && target.info != nil {
		return ExistingReplace
	}
	return ExistingFail
}

// Stage outside the source tree. In particular, downloading from a read-only
// folder must not require write access to it or change its listing.
func (worker *Worker) fetchDownloadArchive(client transferRemote, next request, generation uint64, local string, dereference bool) (err error) {
	parent, err := scpclient.Quote(path.Dir(next.remote))
	if err != nil {
		return err
	}
	base, err := scpclient.Quote("./" + path.Base(next.remote))
	if err != nil {
		return err
	}
	tmp := "/tmp"
	if next.remote == tmp {
		tmp = "/var/tmp"
	}
	dir := path.Join(tmp, ".motty-download-"+rand.Text())
	archive := path.Join(dir, "files.tar.gz")
	if !worker.holdWhilePaused(generation, next.id) {
		return ErrCanceled
	}
	create, stop := context.WithTimeout(context.Background(), 15*time.Second)
	_, err = next.archiveCommand(create, "umask 077 && mkdir -m 700 "+dir, 4096)
	stop()
	if err != nil {
		return ErrArchivePacking
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		// Only delete the generated archive and an empty directory.
		_, cleanErr := next.archiveCommand(cleanup, "rm -f "+archive+" && rmdir "+dir, 4096)
		if cleanErr != nil {
			err = errors.Join(err, fmt.Errorf("sftp: clean up %s: %w", dir, cleanErr))
		}
	}()
	if !worker.holdWhilePaused(generation, next.id) {
		return ErrCanceled
	}
	if info, statErr := client.Lstat(dir); statErr != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return ErrArchivePacking
	}
	ctx, cancel := context.WithCancel(context.Background())
	if !worker.holdSource(next.id, closeOnce{close: func() error { cancel(); return nil }}) {
		cancel()
		return ErrCanceled
	}
	// Disable macOS AppleDouble sidecars: only the SFTP selection belongs
	// in this archive. The ./ prefix also protects option-like file names.
	// Dereference only when the selected root itself is a symlink to a regular
	// file; folder transfers must keep nested links intact.
	tarFlags := "-czf "
	if dereference {
		tarFlags = "-chzf "
	}
	cmd := "cd " + parent + " && env COPYFILE_DISABLE=1 tar " + tarFlags + archive + " " + base
	_, err = next.archiveCommand(ctx, cmd, 4096)
	worker.releaseSource(next.id)
	cancel()
	if !worker.holdWhilePaused(generation, next.id) {
		return ErrCanceled
	}
	if err != nil {
		return ErrArchivePacking
	}
	info, err := client.Lstat(archive)
	if err != nil || !info.Mode().IsRegular() {
		return ErrArchivePacking
	}
	worker.setArchiveStage(next.id, ArchiveDownloading)
	worker.setTotals(next.id, 1, info.Size())
	item := remotePlanItem{remote: archive, mode: 0o600, size: info.Size()}
	written, _, err := worker.downloadFile(client, item, local, "", ExistingFail, nil, generation, next.id, 0, 0)
	if err == nil && written != info.Size() {
		return io.ErrUnexpectedEOF
	}
	return err
}

// planMatchesArchive reports whether every planned item maps directly to its
// path under remoteRoot without skipped or dereferenced nested symlinks, which
// matches remote `tar -czf` (or `tar -chzf` when the selected root itself is a
// symlink to a regular file under SymlinkFollow).
func planMatchesArchive(plan []remotePlanItem, remoteRoot string) bool {
	root := path.Clean(remoteRoot)
	for _, item := range plan {
		if item.skipped {
			return false
		}
		if item.relative == "." && item.followedLink {
			continue
		}
		expected := root
		if item.relative != "." {
			expected = path.Join(root, item.relative)
		}
		if path.Clean(item.remote) != expected {
			return false
		}
	}
	return true
}

// An SSH server controls the archive. Match every entry to a unique SFTP
// item, including its kind and size, before touching the destination. Only
// generated numeric names are opened locally. Links are published later by
// the ordinary download path and are never traversed during unpacking.
func unpackDownloadArchive(archive, base string, plan []remotePlanItem, active func() bool) ([]string, error) {
	file, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	gz, err := gzip.NewReader(archiveReader{file, active})
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	pending := make(map[string]int, len(plan))
	for i, item := range plan {
		pending[path.Join(base, item.relative)] = i
	}
	if len(pending) != len(plan) {
		return nil, ErrArchiveMismatch
	}
	files := make([]string, len(plan))
	regular := make(map[string]string)
	buf := make([]byte, 64<<10)
	for range plan {
		if !active() {
			return nil, ErrCanceled
		}
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, ErrArchiveMismatch
		}
		if err != nil {
			return nil, err
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		i, ok := pending[name]
		if !ok {
			return nil, ErrArchiveMismatch
		}
		item := plan[i]
		switch {
		case item.directory:
			if h.Typeflag != tar.TypeDir {
				return nil, ErrArchiveMismatch
			}
		case item.link != "":
			if h.Typeflag != tar.TypeSymlink || h.Linkname != item.link {
				return nil, ErrArchiveMismatch
			}
		default:
			files[i] = filepath.Join(filepath.Dir(archive), strconv.Itoa(i))
			if err := unpackDownloadFile(tr, h, files[i], item.size, regular, buf, active); err != nil {
				return nil, err
			}
			regular[name] = files[i]
		}
		delete(pending, name)
	}
	if _, err := tr.Next(); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, ErrArchiveMismatch
	}
	// tar stops at its end marker before gzip verifies the trailer. Accept
	// only zero padding, and check the checksum before publishing any file.
	for {
		n, err := gz.Read(buf)
		for _, b := range buf[:n] {
			if b != 0 {
				return nil, ErrArchiveMismatch
			}
		}
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func unpackDownloadFile(tr *tar.Reader, h *tar.Header, dest string, size int64, regular map[string]string, buf []byte, active func() bool) error {
	var source io.Reader = tr
	switch h.Typeflag {
	case tar.TypeReg:
		if h.Size != size {
			return ErrArchiveMismatch
		}
	case tar.TypeLink:
		// tar coalesces hard links. SFTP would download two independent
		// regular files, so copy only a previously verified regular entry.
		prior, ok := regular[strings.TrimPrefix(h.Linkname, "./")]
		if !ok {
			return ErrArchiveMismatch
		}
		file, err := os.Open(prior)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if info.Size() != size {
			return ErrArchiveMismatch
		}
		source = archiveReader{file, active}
	default:
		return ErrArchiveMismatch
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	written, err := io.CopyBuffer(out, source, buf)
	if err == nil && written != size {
		err = ErrArchiveMismatch
	}
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}
