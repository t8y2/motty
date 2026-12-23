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
	"time"

	"motty/internal/scpclient"
)

var ErrArchiveUnavailable = errors.New("sftp: remote tar.gz extraction unavailable")

func (worker *Worker) QueueCompressedUpload(local, remote string, recursive bool, run ArchiveCommand) (uint64, bool) {
	return worker.queueCompressedUpload(local, remote, recursive, run, false)
}

// QueueCompressedUploadWithFallback queues an automatic compressed upload.
// If the server cannot run the archive commands, the worker continues with an
// ordinary upload instead of failing the transfer.
func (worker *Worker) QueueCompressedUploadWithFallback(local, remote string, recursive bool, run ArchiveCommand) (uint64, bool) {
	return worker.queueCompressedUpload(local, remote, recursive, run, true)
}

func (worker *Worker) queueCompressedUpload(local, remote string, recursive bool, run ArchiveCommand, fallback bool) (uint64, bool) {
	if run == nil || local == "" || !path.IsAbs(remote) || path.Clean(remote) != remote || remote == "/" {
		return 0, false
	}
	return worker.enqueueTransfer(request{operation: OperationUpload, local: local, remote: remote,
		recursive: recursive, policy: ExistingFail, archiveCommand: run, archiveFallback: fallback})
}

func (worker *Worker) ContinueCompressedUpload(snapshot TransferSnapshot, run ArchiveCommand) (uint64, bool) {
	if run == nil || snapshot.Operation != OperationUpload || snapshot.ArchiveStage == 0 {
		return 0, false
	}
	if snapshot.keepBothBase != "" {
		return worker.enqueueTransfer(request{operation: OperationUpload, local: snapshot.Source,
			remote: snapshot.keepBothBase, policy: ExistingKeepBoth, archiveCommand: run,
			archiveFallback: snapshot.ArchiveFallback})
	}
	return worker.queueCompressedUpload(snapshot.Source, snapshot.Destination, snapshot.Recursive, run, snapshot.ArchiveFallback)
}

func (worker *Worker) uploadCompressed(remote Remote, next request, generation uint64, skipped *UploadSkips) (files int, bytes, resumed int64, err error) {
	client, ok := remote.(transferRemote)
	if !ok {
		return 0, 0, 0, ErrArchiveUnavailable
	}
	active := func() bool { return worker.holdWhilePaused(generation, next.id) }
	worker.setArchiveStage(next.id, ArchivePacking)
	info, plan, err := planLocalChecked(next.local, next.recursive, worker.getSymlinkMode(), active)
	if err != nil {
		return 0, 0, 0, err
	}
	if len(plan) == 1 && plan[0].relative == "." && plan[0].skipped {
		worker.setTotals(next.id, 1, 0)
		if skipped != nil {
			skipped.Files++
		}
		worker.setProgress(next.id, 1, 0, 0)
		return 1, 0, 0, nil
	}
	if len(plan) == 1 && plan[0].relative == "." && plan[0].link != "" {
		worker.setTotals(next.id, 1, 0)
		linkTarget, convErr := worker.remoteRelative(plan[0].link)
		if convErr != nil {
			return 0, 0, 0, convErr
		}
		if err := putRemoteLink(client, next.remote, linkTarget, next.policy); err != nil {
			return 0, 0, 0, err
		}
		worker.setProgress(next.id, 1, 0, 0)
		return 1, 0, 0, nil
	}
	total, logical := planTotals(plan)
	worker.setTotals(next.id, total, 0)
	existing, err := archiveDestination(client, next.remote, info, next.policy)
	if err != nil {
		return 0, 0, 0, err
	}
	if existing != nil && !info.IsDir() && next.policy == ExistingSkip {
		*skipped = UploadSkips{Files: 1, Bytes: logical}
		worker.setTotals(next.id, total, logical)
		return total, logical, 0, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !worker.holdSource(next.id, closeOnce{close: func() error { cancel(); return nil }}) {
		return 0, 0, 0, ErrCanceled
	}
	defer worker.releaseSource(next.id)
	command := func(ctx context.Context, cmd string) error {
		if !active() {
			return ErrCanceled
		}
		_, err := next.archiveCommand(ctx, cmd, 4096)
		if errors.Is(ctx.Err(), context.Canceled) {
			return ErrCanceled
		}
		return err
	}
	probe, stopProbe := context.WithTimeout(ctx, 15*time.Second)
	err = command(probe, "command -v tar >/dev/null && command -v gzip >/dev/null")
	stopProbe()
	if err != nil {
		if errors.Is(err, ErrCanceled) {
			return 0, 0, 0, err
		}
		return 0, 0, 0, ErrArchiveUnavailable
	}

	archive, err := os.CreateTemp("", "motty-*.tar.gz")
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() {
		if removeErr := os.Remove(archive.Name()); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
	}()
	err = worker.packUpload(archive, info, plan, active)
	closeErr := archive.Close()
	if err != nil || closeErr != nil {
		return 0, 0, 0, errors.Join(err, closeErr)
	}
	packed, err := os.Stat(archive.Name())
	if err != nil {
		return 0, 0, 0, err
	}

	// Only a freshly created, private sibling is ever passed to tar. The
	// archive has one fixed root. User file names never enter the command.
	stage := path.Join(path.Dir(next.remote), ".motty-upload-"+rand.Text())
	quoted, err := scpclient.Quote(stage)
	if err != nil {
		return 0, 0, 0, err
	}
	// Let mkdir acknowledge creation even if canceled in flight. Otherwise
	// cancellation could lose the only evidence that this directory is ours.
	create, stopCreate := context.WithTimeout(context.Background(), 15*time.Second)
	err = command(create, "mkdir -m 700 "+quoted)
	stopCreate()
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		_, cleanErr := next.archiveCommand(cleanup, "chmod -R u+rwX "+quoted+"; rm -rf "+quoted, 4096)
		if cleanErr != nil {
			err = errors.Join(err, fmt.Errorf("sftp: clean up %s: %w", stage, cleanErr))
		}
	}()
	// A chroot can give the SSH shell and SFTP different views of the path.
	if dir, statErr := client.Lstat(stage); statErr != nil || !dir.IsDir() || dir.Mode().Perm()&0o077 != 0 {
		return 0, 0, 0, ErrArchiveUnavailable
	}
	worker.setArchiveStage(next.id, ArchiveUploading)
	worker.setTotals(next.id, total, packed.Size())
	bytes, _, err = worker.uploadFileWithOptions(client, archive.Name(), path.Join(stage, "upload.tar.gz"),
		packed, ExistingFail, generation, next.id, 0, newFileSink(worker, next.id, 0, 0), uploadStreamOptions{isolated: true})
	if err != nil {
		return 0, bytes, 0, err
	}
	worker.setArchiveStage(next.id, ArchiveExtracting)
	flags := "-xzo" // extract as the SSH user, including on a root session
	if localPermissionBits() {
		flags += "p"
	}
	if !worker.preserveTimes() {
		flags += "m"
	}
	if err := command(ctx, "cd "+quoted+" && tar "+flags+"f upload.tar.gz"); err != nil {
		if errors.Is(err, ErrCanceled) {
			return 0, bytes, 0, err
		}
		return 0, bytes, 0, ErrArchiveUnavailable
	}
	if !active() {
		return 0, bytes, 0, ErrCanceled
	}
	payload := path.Join(stage, "payload")
	if info.IsDir() && existing != nil {
		err = worker.mergeArchive(client, next, generation, payload, info, plan, skipped)
	} else {
		err = worker.publishArchive(client, next.remote, payload, info, next.policy, generation, next.id, skipped)
	}
	if err != nil {
		return 0, bytes, 0, err
	}
	// History reports the logical size, including any skipped files, just
	// like an ordinary upload. Only wire bytes feed the live rate.
	worker.setTotals(next.id, total, logical)
	return total, logical, 0, nil
}

func (worker *Worker) packUpload(out io.Writer, root os.FileInfo, plan []localPlanItem, active func() bool) error {
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	if root.IsDir() {
		if err := tw.WriteHeader(&tar.Header{Name: "payload", Typeflag: tar.TypeDir, Mode: int64(root.Mode().Perm()), ModTime: root.ModTime()}); err != nil {
			return err
		}
	}
	// Keep one copy buffer across all the small files in a folder.
	buf := make([]byte, 64<<10)
	for i := range plan {
		if !active() {
			return ErrCanceled
		}
		item := &plan[i]
		if item.skipped {
			continue
		}
		relative, err := worker.remoteRelative(item.relative)
		if err != nil {
			return err
		}
		name, err := joinRemoteWithin("payload", relative)
		if err != nil {
			return err
		}
		item.relative = relative
		h := tar.Header{Format: tar.FormatGNU, Name: name, Mode: int64(item.info.Mode().Perm()), ModTime: item.info.ModTime()}
		switch {
		case item.directory:
			h.Typeflag = tar.TypeDir
		case item.link != "":
			h.Typeflag = tar.TypeSymlink
			item.link, err = worker.remoteRelative(item.link)
			if err != nil {
				return err
			}
			h.Linkname = item.link
		default:
			h.Typeflag, h.Size = tar.TypeReg, item.info.Size()
		}
		if err := tw.WriteHeader(&h); err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg {
			if err := packRegularFile(tw, item, active, buf); err != nil {
				return err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func packRegularFile(out io.Writer, item *localPlanItem, active func() bool, buf []byte) error {
	file, err := os.Open(item.local)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, item.info) || info.Size() != item.info.Size() || !info.ModTime().Equal(item.info.ModTime()) {
		return fmt.Errorf("sftp: source changed: %s", item.local)
	}
	if _, err = io.CopyBuffer(out, archiveReader{file, active}, buf); err != nil {
		return err
	}
	after, err := file.Stat()
	if err == nil && (after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime())) {
		return fmt.Errorf("sftp: source changed: %s", item.local)
	}
	return err
}

// Check before packing and again at publication. Never follow an existing
// link, including one under a directory the user agreed to merge.
func archiveDestination(client transferRemote, name string, source os.FileInfo, policy ExistingPolicy) (os.FileInfo, error) {
	info, exists, err := remoteLstat(client, name)
	if err != nil || !exists {
		return nil, err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, name)
	case info.IsDir() != source.IsDir() || (!info.IsDir() && !info.Mode().IsRegular()) || (info.IsDir() && policy == ExistingFail):
		return nil, &ConflictError{Path: name}
	case policy == ExistingFail:
		return nil, &ConflictError{Path: name, source: source, destination: info}
	}
	return info, nil
}

func (worker *Worker) publishArchive(client transferRemote, dest, payload string, info os.FileInfo, policy ExistingPolicy, generation, id uint64, skipped *UploadSkips) error {
	existing, err := archiveDestination(client, dest, info, policy)
	if err != nil {
		return err
	}
	if existing == nil {
		// Plain SSH_FXP_RENAME refuses a name that appeared during upload.
		return worker.finalizeUpload(generation, id, "rename", func() error { return client.Rename(payload, dest) })
	}
	if info.IsDir() {
		return &ConflictError{Path: dest}
	}
	if policy == ExistingSkip {
		skipped.Files++
		skipped.Bytes += info.Size()
		return nil
	}
	if err := client.Chmod(payload, existing.Mode().Perm()); err != nil {
		return err
	}
	proof := commitProof{size: info.Size()}
	if worker.preserveTimes() {
		proof.modTime = info.ModTime()
	}
	var timer *time.Timer
	err = worker.commitUpload(&timer, client, generation, id, payload, dest, true, proof)
	if timer != nil {
		timer.Stop()
	}
	return err
}

// The common case publishes the complete tree with a single rename. A
// confirmed merge needs the same per-entry checks as an ordinary upload.
// WalkDir ordered parents first. Restore their modes last, even on failure.
func (worker *Worker) mergeArchive(client transferRemote, next request, generation uint64, payload string, root os.FileInfo, plan []localPlanItem, skipped *UploadSkips) (err error) {
	var modes []directoryMode
	defer func() {
		for i := len(modes) - 1; i >= 0; i-- {
			dir := modes[i]
			if modeErr := client.Chmod(dir.path, dir.mode.Perm()); modeErr != nil {
				err = errors.Join(err, modeErr)
			}
		}
	}()
	prepare := func(dest, staged string, source os.FileInfo) error {
		if source.Mode().Perm()&0o700 != 0o700 {
			if err := client.Chmod(staged, 0o700); err != nil {
				return err
			}
		}
		exists, original, err := ensureRemoteDirectory(client, dest)
		if err != nil {
			return err
		}
		if exists {
			if original.Mode().Perm()&0o300 == 0o300 {
				return nil
			}
			source = original
		} else if !localPermissionBits() {
			return nil
		}
		modes = append(modes, directoryMode{path: dest, mode: source.Mode()})
		return nil
	}
	if err := prepare(next.remote, payload, root); err != nil {
		return err
	}
	for _, item := range plan {
		if !worker.holdWhilePaused(generation, next.id) {
			return ErrCanceled
		}
		if item.skipped {
			if skipped != nil {
				skipped.Files++
			}
			continue
		}
		dest := path.Join(next.remote, item.relative)
		staged := path.Join(payload, item.relative)
		switch {
		case item.directory:
			err = prepare(dest, staged, item.info)
		case item.link != "":
			err = putRemoteLink(client, dest, item.link, next.policy)
		default:
			err = worker.publishArchive(client, dest, staged, item.info, next.policy, generation, next.id, skipped)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
