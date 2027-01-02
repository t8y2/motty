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
	"slices"
	"strings"
	"time"

	"motty/internal/scpclient"
)

var ErrArchiveUnavailable = errors.New("sftp: remote tar.gz extraction unavailable")

func (worker *Worker) QueueCompressedUpload(local, remote string, recursive bool, run ArchiveCommand) (uint64, bool) {
	return worker.queueCompressedUpload(local, remote, recursive, ExistingFail, false, run)
}

// QueueCompressedUploadWithFallback queues an automatic compressed upload.
// If the server cannot run the archive commands, the worker continues with an
// ordinary upload instead of failing the transfer.
func (worker *Worker) QueueCompressedUploadWithFallback(local, remote string, recursive bool, run ArchiveCommand) (uint64, bool) {
	return worker.queueCompressedUpload(local, remote, recursive, ExistingFail, true, run)
}

func (worker *Worker) queueCompressedUpload(local, remote string, recursive bool, policy ExistingPolicy, fallback bool, run ArchiveCommand) (uint64, bool) {
	if run == nil || local == "" || !path.IsAbs(remote) || path.Clean(remote) != remote || remote == "/" {
		return 0, false
	}
	return worker.enqueueTransfer(request{operation: OperationUpload, local: local, remote: remote,
		recursive: recursive, policy: policy, archiveCommand: run, archiveFallback: fallback})
}

// QueueCompressedUploads packs several top-level local paths into one archive
// and publishes each beneath remoteDir. A directory source is packed with its
// contents. recursive records whether the selection includes a directory.
func (worker *Worker) QueueCompressedUploads(locals []string, remoteDir string, recursive bool, run ArchiveCommand) (uint64, bool) {
	return worker.queueCompressedUploads(locals, remoteDir, recursive, ExistingFail, run)
}

func archiveBatch(sources []string) *ArchiveBatch {
	if len(sources) == 0 {
		return nil
	}
	return &ArchiveBatch{Sources: slices.Clone(sources)}
}

func (worker *Worker) queueCompressedUploads(locals []string, remoteDir string, recursive bool, policy ExistingPolicy, run ArchiveCommand) (uint64, bool) {
	if run == nil || len(locals) < 2 || remoteDir == "" || !path.IsAbs(remoteDir) || path.Clean(remoteDir) != remoteDir {
		return 0, false
	}
	for _, local := range locals {
		if local == "" {
			return 0, false
		}
	}
	switch policy {
	case ExistingFail, ExistingReplace, ExistingSkip, ExistingKeepBoth:
	default:
		return 0, false
	}
	return worker.enqueueTransfer(request{operation: OperationUpload, remote: remoteDir,
		recursive: recursive, policy: policy, archiveCommand: run, archiveSources: slices.Clone(locals)})
}

func (worker *Worker) ContinueCompressedUpload(snapshot TransferSnapshot, run ArchiveCommand) (uint64, bool) {
	if run == nil || snapshot.Operation != OperationUpload || snapshot.ArchiveStage == 0 {
		return 0, false
	}
	if snapshot.Archive != nil {
		return worker.queueCompressedUploads(snapshot.Archive.Sources, snapshot.Destination, snapshot.Recursive, snapshot.archivePolicy, run)
	}
	if snapshot.keepBothBase != "" {
		return worker.enqueueTransfer(request{operation: OperationUpload, local: snapshot.Source,
			remote: snapshot.keepBothBase, policy: ExistingKeepBoth, archiveCommand: run,
			archiveFallback: snapshot.ArchiveFallback})
	}
	return worker.enqueueTransfer(request{operation: OperationUpload, local: snapshot.Source,
		remote: snapshot.Destination, recursive: snapshot.Recursive, policy: snapshot.archivePolicy,
		archiveCommand: run, archiveFallback: snapshot.ArchiveFallback})
}

func (worker *Worker) uploadCompressed(remote Remote, next request, generation uint64, skipped *UploadSkips) (files int, bytes, resumed int64, err error) {
	if len(next.archiveSources) > 0 {
		return worker.uploadCompressedBundle(remote, next, generation, skipped)
	}
	client, ok := remote.(transferRemote)
	if !ok {
		return 0, 0, 0, ErrArchiveUnavailable
	}
	active := func() bool { return worker.holdWhilePaused(generation, next.id) }
	worker.setArchiveStage(next.id, ArchivePacking)
	info, plan, err := planLocalChecked(next.local, next.recursive, active)
	if err != nil {
		return 0, 0, 0, err
	}
	if err := worker.encodeLocalPlan(plan); err != nil {
		return 0, 0, 0, err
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
	var payloadDir *tar.Header
	if info.IsDir() {
		payloadDir = &tar.Header{Name: "payload", Typeflag: tar.TypeDir, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime()}
	}
	uploaded, published, err := worker.transferArchive(client, next, generation, active, total,
		func(out io.Writer) error { return worker.packUpload(out, payloadDir, plan, active) },
		func(payload string, _ int64) error {
			if info.IsDir() && existing != nil {
				return worker.mergeArchive(client, next, generation, payload, info, plan, skipped)
			}
			return worker.publishArchive(newFileOwners(client), next.remote, payload, info, next.policy, generation, next.id, skipped)
		})
	if !published {
		if err == nil {
			err = ErrArchiveUnavailable
		}
		return 0, uploaded, 0, err
	}
	// History reports the logical size, including any skipped files, just
	// like an ordinary upload. Only wire bytes feed the live rate.
	worker.setTotals(next.id, total, logical)
	return total, logical, 0, err
}

// archiveBundleRoot is one top-level local path packed into a bundled
// compressed upload and the remote name it is published under.
type archiveBundleRoot struct {
	local string
	info  os.FileInfo
	dir   bool
	name  string
	// merge means an existing destination directory that missing entries are
	// merged into instead of publishing the whole root in one rename.
	merge      bool
	start, end int
}

func (worker *Worker) uploadCompressedBundle(remote Remote, next request, generation uint64, skipped *UploadSkips) (files int, bytes, resumed int64, err error) {
	client, ok := remote.(transferRemote)
	if !ok {
		return 0, 0, 0, ErrArchiveUnavailable
	}
	active := func() bool { return worker.holdWhilePaused(generation, next.id) }
	worker.setArchiveStage(next.id, ArchivePacking)
	roots, err := worker.planBundleRoots(next.archiveSources, active)
	if err != nil {
		return 0, 0, 0, err
	}
	if err := worker.resolveBundleDestinations(client, next, roots); err != nil {
		return 0, 0, 0, err
	}
	plan, err := worker.planBundleItems(roots, active)
	if err != nil {
		return 0, 0, 0, err
	}
	total, logical := planTotals(plan)
	worker.setTotals(next.id, total, 0)
	payloadDir := &tar.Header{Name: "payload", Typeflag: tar.TypeDir, Mode: 0o700, ModTime: time.Now()}
	uploaded, published, err := worker.transferArchive(client, next, generation, active, total,
		func(out io.Writer) error { return worker.packUpload(out, payloadDir, plan, active) },
		func(payload string, _ int64) error {
			owners := newFileOwners(client)
			for index := range roots {
				root := &roots[index]
				if !root.merge {
					policy := next.policy
					if policy == ExistingKeepBoth {
						policy = ExistingFail
					}
					if err := worker.publishArchive(owners, path.Join(next.remote, root.name), path.Join(payload, root.name), root.info, policy, generation, next.id, skipped); err != nil {
						return err
					}
					continue
				}
				policy := next.policy
				if policy == ExistingKeepBoth {
					policy = ExistingSkip
				}
				if err := worker.publishArchiveTree(owners, next, generation, payload, next.remote, nil, plan[root.start:root.end], skipped, policy); err != nil {
					return err
				}
			}
			return nil
		})
	if !published {
		if err == nil {
			err = ErrArchiveUnavailable
		}
		return 0, uploaded, 0, err
	}
	worker.setTotals(next.id, total, logical)
	return total, logical, 0, err
}

func (worker *Worker) planBundleRoots(sources []string, active func() bool) ([]archiveBundleRoot, error) {
	roots := make([]archiveBundleRoot, 0, len(sources))
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		if !active() {
			return nil, ErrCanceled
		}
		cleaned := filepath.Clean(source)
		info, err := os.Lstat(cleaned)
		if err != nil {
			return nil, err
		}
		if _, isLink, _ := ReadLocalLink(cleaned, info); isLink {
			return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, source)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("sftp: unsupported local file type: %s", source)
		}
		base := filepath.Base(cleaned)
		name, err := worker.remoteRelative(base)
		if err != nil {
			return nil, err
		}
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			return nil, fmt.Errorf("sftp: invalid upload name: %s", base)
		}
		if seen[name] {
			return nil, fmt.Errorf("sftp: duplicate upload name: %s", base)
		}
		seen[name] = true
		roots = append(roots, archiveBundleRoot{local: cleaned, info: info, dir: info.IsDir(), name: name})
	}
	return roots, nil
}

func (worker *Worker) resolveBundleDestinations(client transferRemote, next request, roots []archiveBundleRoot) error {
	if next.policy != ExistingKeepBoth {
		for index := range roots {
			root := &roots[index]
			existing, err := archiveDestination(client, path.Join(next.remote, root.name), root.info, next.policy)
			if err != nil {
				return err
			}
			if root.dir && existing != nil {
				root.merge = true
			}
		}
		return nil
	}
	taken := make(map[string]bool, len(roots))
	for _, root := range roots {
		taken[strings.ToLower(root.name)] = true
	}
	for i := range roots {
		root := &roots[i]
		dest := path.Join(next.remote, root.name)
		existing, exists, err := remoteLstat(client, dest)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if root.dir {
			if existing.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: %s", ErrSymbolicLink, dest)
			}
			if !existing.IsDir() {
				return &ConflictError{Path: dest}
			}
			root.merge = true
			continue
		}
		numbered := ""
		for n := 1; n <= 1000; n++ {
			candidate := NumberedCopyName(root.name, n)
			key := strings.ToLower(candidate)
			if taken[key] {
				continue
			}
			taken[key] = true
			candidatePath := path.Join(next.remote, candidate)
			_, onServer, err := remoteLstat(client, candidatePath)
			if err != nil {
				return err
			}
			if onServer || worker.uploadCopyTaken(next.id, candidatePath) {
				continue
			}
			numbered = candidate
			break
		}
		if numbered == "" {
			return fmt.Errorf("sftp: no free numbered name for %s", root.name)
		}
		root.name = numbered
	}
	return nil
}

func (worker *Worker) uploadCopyTaken(id uint64, candidate string) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	cleaned := path.Clean(candidate)
	for i := range worker.transfers {
		other := &worker.transfers[i]
		if other.snapshot.ID != id && !other.settled && other.snapshot.Operation == OperationUpload &&
			strings.EqualFold(path.Clean(other.snapshot.Destination), cleaned) {
			return true
		}
	}
	return false
}

func (worker *Worker) planBundleItems(roots []archiveBundleRoot, active func() bool) ([]localPlanItem, error) {
	var plan []localPlanItem
	items := 0
	for index := range roots {
		root := &roots[index]
		if !active() {
			return nil, ErrCanceled
		}
		items++
		if items > maxTransferItems {
			return nil, fmt.Errorf("sftp: directory exceeds %d transfer items", maxTransferItems)
		}
		root.start = len(plan)
		plan = append(plan, localPlanItem{local: root.local, relative: root.name, info: root.info, directory: root.dir})
		root.end = len(plan)
		if !root.dir {
			continue
		}
		rootPath := filepath.Clean(root.local)
		err := filepath.WalkDir(rootPath, func(current string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !active() {
				return ErrCanceled
			}
			relative, err := filepath.Rel(rootPath, current)
			if err != nil {
				return err
			}
			relative = filepath.ToSlash(relative)
			if relative == "." {
				return nil
			}
			items++
			if items > maxTransferItems {
				return fmt.Errorf("sftp: directory exceeds %d transfer items", maxTransferItems)
			}
			if depth := pathDepth(relative); depth > maxTransferDepth {
				return fmt.Errorf("sftp: directory exceeds transfer depth %d", maxTransferDepth)
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			encoded, err := worker.remoteRelative(relative)
			if err != nil {
				return err
			}
			name := root.name + "/" + encoded
			if target, isLink, linkErr := ReadLocalLink(current, info); isLink {
				if linkErr != nil {
					return linkErr
				}
				remoteTarget, err := remoteLinkTargetFromLocal(rootPath, current, target, info)
				if err != nil {
					return err
				}
				link, err := worker.remoteRelative(remoteTarget)
				if err != nil {
					return err
				}
				plan = append(plan, localPlanItem{local: current, relative: name, info: info, link: link})
				return nil
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return fmt.Errorf("sftp: unsupported local file type: %s", current)
			}
			plan = append(plan, localPlanItem{local: current, relative: name, info: info, directory: info.IsDir()})
			return nil
		})
		if err != nil {
			return nil, err
		}
		root.end = len(plan)
		indexLast(plan[root.start:root.end], root.name+"/index.html")
	}
	return plan, nil
}

// encodeLocalPlan names a single local tree in the server's encoding. Packing
// takes names already in that form.
func (worker *Worker) encodeLocalPlan(plan []localPlanItem) error {
	for i := range plan {
		item := &plan[i]
		relative, err := worker.remoteRelative(item.relative)
		if err != nil {
			return err
		}
		item.relative = relative
		if item.link != "" {
			link, err := worker.remoteRelative(item.link)
			if err != nil {
				return err
			}
			item.link = link
		}
	}
	return nil
}

// transferArchive packs through pack, uploads the archive to a private staging
// directory, extracts it there, and runs publish while the payload exists.
// published reports whether publish completed before any cleanup error.
func (worker *Worker) transferArchive(client transferRemote, next request, generation uint64, active func() bool, total int, pack func(io.Writer) error, publish func(payload string, uploaded int64) error) (uploaded int64, published bool, err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !worker.holdSource(next.id, closeOnce{close: func() error { cancel(); return nil }}) {
		return 0, false, ErrCanceled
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
			return 0, false, err
		}
		return 0, false, ErrArchiveUnavailable
	}

	archive, err := os.CreateTemp("", "motty-*.tar.gz")
	if err != nil {
		return 0, false, err
	}
	defer func() {
		if removeErr := os.Remove(archive.Name()); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
	}()
	err = pack(archive)
	closeErr := archive.Close()
	if err != nil || closeErr != nil {
		return 0, false, errors.Join(err, closeErr)
	}
	packed, err := os.Stat(archive.Name())
	if err != nil {
		return 0, false, err
	}

	// Only a freshly created, private sibling is ever passed to tar. The
	// archive has one fixed root. User file names never enter the command.
	stage := path.Join(path.Dir(next.remote), ".motty-upload-"+rand.Text())
	quoted, err := scpclient.Quote(stage)
	if err != nil {
		return 0, false, err
	}
	// Let mkdir acknowledge creation even if canceled in flight. Otherwise
	// cancellation could lose the only evidence that this directory is ours.
	create, stopCreate := context.WithTimeout(context.Background(), 15*time.Second)
	err = command(create, "mkdir -m 700 "+quoted)
	stopCreate()
	if err != nil {
		return 0, false, err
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
		return 0, false, ErrArchiveUnavailable
	}
	worker.setArchiveStage(next.id, ArchiveUploading)
	worker.setTotals(next.id, total, packed.Size())
	uploaded, _, err = worker.uploadFileWithOptions(client, archive.Name(), path.Join(stage, "upload.tar.gz"),
		packed, ExistingFail, generation, next.id, 0, newFileSink(worker, next.id, 0, 0), uploadStreamOptions{isolated: true})
	if err != nil {
		return uploaded, false, err
	}
	worker.setArchiveStage(next.id, ArchiveExtracting)
	if err := command(ctx, archiveExtractCommand(quoted, localPermissionBits(), worker.preserveTimes())); err != nil {
		if errors.Is(err, ErrCanceled) {
			return uploaded, false, err
		}
		return uploaded, false, ErrArchiveUnavailable
	}
	if !active() {
		return uploaded, false, ErrCanceled
	}
	payload := path.Join(stage, "payload")
	if err := publish(payload, uploaded); err != nil {
		return uploaded, false, err
	}
	return uploaded, true, nil
}

// archiveExtractCommand keeps source modes when they are meaningful. For
// Windows sources, explicitly request the server's umask even as root.
func archiveExtractCommand(stage string, keepModes, keepTimes bool) string {
	flags := "-xzo" // extract as the SSH user, including on a root session
	option := " --no-same-permissions"
	if keepModes {
		flags += "p"
		option = ""
	}
	if !keepTimes {
		flags += "m"
	}
	// A verbose tar can list enough names to exceed the SSH output limit.
	return "cd " + stage + " && tar" + option + " " + flags + "f upload.tar.gz >/dev/null"
}

func (worker *Worker) packUpload(out io.Writer, payloadDir *tar.Header, plan []localPlanItem, active func() bool) error {
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	if payloadDir != nil {
		if err := tw.WriteHeader(payloadDir); err != nil {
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
		name, err := joinRemoteWithin("payload", item.relative)
		if err != nil {
			return err
		}
		h := tar.Header{Format: tar.FormatGNU, Name: name, Mode: int64(item.info.Mode().Perm()), ModTime: item.info.ModTime()}
		switch {
		case item.directory:
			h.Typeflag = tar.TypeDir
		case item.link != "":
			h.Typeflag = tar.TypeSymlink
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
	case info.IsDir() != source.IsDir() || (!info.IsDir() && !info.Mode().IsRegular()):
		return nil, &ConflictError{Path: name}
	case policy == ExistingFail:
		return nil, &ConflictError{Path: name, source: source, destination: info}
	}
	return info, nil
}

func (worker *Worker) publishArchive(owners *fileOwners, dest, payload string, info os.FileInfo, policy ExistingPolicy, generation, id uint64, skipped *UploadSkips) error {
	client := owners.client
	existing, err := archiveDestination(client, dest, info, policy)
	if err != nil {
		return err
	}
	if existing == nil {
		// Plain SSH_FXP_RENAME refuses a name that appeared during upload.
		return worker.finalizeUpload(generation, id, "rename", func() error { return client.Rename(payload, dest) })
	}
	if info.IsDir() {
		return &ConflictError{Path: dest, source: info, destination: existing}
	}
	if policy == ExistingSkip {
		skipped.Files++
		skipped.Bytes += info.Size()
		return nil
	}
	if err := worker.finalizeUpload(generation, id, "chown", func() error {
		owner, err := owners.original(dest, existing)
		if err != nil {
			return err
		}
		// Everything was unpacked before the first listing, so one will do for all.
		return owners.carry(payload, owner, 0)
	}); err != nil {
		return err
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
func (worker *Worker) mergeArchive(client transferRemote, next request, generation uint64, payload string, root os.FileInfo, plan []localPlanItem, skipped *UploadSkips) error {
	return worker.publishArchiveTree(newFileOwners(client), next, generation, payload, next.remote, root, plan, skipped, next.policy)
}

// publishArchiveTree merges each planned entry beneath rootDest. A non-nil
// root describes the single source whose contents fill payload, while an
// existing bundled directory lists its own root and entries in plan.
func (worker *Worker) publishArchiveTree(owners *fileOwners, next request, generation uint64, payload, rootDest string, root os.FileInfo, plan []localPlanItem, skipped *UploadSkips, policy ExistingPolicy) (err error) {
	client := owners.client
	folders := &remoteFolders{worker: worker, client: client, generation: generation, transferID: next.id, strict: true}
	defer func() { err = folders.finish(err) }()
	prepare := func(dest, staged string, source os.FileInfo) error {
		if source.Mode().Perm()&0o700 != 0o700 {
			if err := client.Chmod(staged, 0o700); err != nil {
				return err
			}
		}
		_, original, err := ensureRemoteRootState(client, dest, source, ExistingReplace)
		if err != nil {
			return err
		}
		return folders.add(directoryMode{path: dest, mode: source.Mode(), skip: !localPermissionBits()}, original)
	}
	if root != nil {
		if err := prepare(rootDest, payload, root); err != nil {
			return err
		}
	}
	for _, item := range plan {
		if !worker.holdWhilePaused(generation, next.id) {
			return ErrCanceled
		}
		dest := path.Join(rootDest, item.relative)
		staged := path.Join(payload, item.relative)
		switch {
		case item.directory:
			err = prepare(dest, staged, item.info)
		case item.link != "":
			err = putRemoteLink(client, dest, item.link, policy)
		default:
			err = worker.publishArchive(owners, dest, staged, item.info, policy, generation, next.id, skipped)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
