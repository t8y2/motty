package sftpclient

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"motty/internal/scpclient"
)

// The SCP transfers differ from the SFTP ones in what the protocol allows: a
// file is written under its final name (there is no staged replacement and no
// resume, so ExistingResume acts as Replace), the totals of a download are not
// known beforehand, and for a folder upload the existing-file policy applies to
// the folder as a whole.

// cancelReader checks for cancellation and pause before each read.
type cancelReader struct {
	worker     *Worker
	reader     io.Reader
	generation uint64
	id         uint64
	onRead     func(int)
}

func (r *cancelReader) Read(p []byte) (int, error) {
	if !r.worker.proceed(r.generation, r.id) {
		return 0, ErrCanceled
	}
	count, err := r.reader.Read(p)
	if count > 0 {
		r.onRead(count)
	}
	return count, err
}

// proceed waits while the transfer is paused and reports whether it goes on.
func (worker *Worker) proceed(generation, id uint64) bool {
	if id != 0 {
		return worker.holdWhilePaused(generation, id)
	}
	return !worker.canceled(generation)
}

type scpFileDownloader struct {
	worker       *Worker
	next         request
	generation   uint64
	localPath    string
	filesDone    int
	bytesBase    int64
	bytesUsed    int64
	maxTotalSize int64
	written      int64
	skipped      bool
}

func (worker *Worker) scpDownload(remote *scpRemote, next request, generation uint64, skipped *UploadSkips) (files int, bytes int64, resumed int64, err error) {
	plan, totalBytes, err := worker.scanRemote(remote, next.remote, next.recursive, generation, next.id, false)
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
		if err := putLocalLink(next.local, worker.localRelative(plan[0].link), next.policy); err != nil {
			return 0, 0, 0, err
		}
		worker.setProgress(next.id, 1, 0, 0)
		return 1, 0, 0, nil
	}
	rootIsDirectory := plan[0].directory
	var paths []string
	totalFiles := 1
	if rootIsDirectory {
		paths = worker.appendRemoteFilePaths(nil, plan, "")
		totalFiles = len(paths)
	}
	worker.setTotals(next.id, totalFiles, totalBytes)
	var details *TransferFiles
	var dirModes []directoryMode
	if rootIsDirectory {
		details = worker.beginTransferFiles(next.id, paths)
		existing, info, err := ensureLocalRoot(next.local, next.policy)
		if err != nil {
			return 0, 0, 0, err
		}
		mode := plan[0].mode
		if existing {
			mode = info.Mode()
		}
		dirModes = append(dirModes, directoryMode{path: next.local, mode: mode})
	}
	if rootIsDirectory {
		defer func() { applyLocalDirectoryModes(dirModes) }()
	}
	maxTotalSize := remote.client.Limits().MaxTotalSize
	var wireBytes int64
	type deferredLocalLink struct {
		localPath string
		relative  string
		target    string
	}
	var deferredLinks []deferredLocalLink
	for _, item := range plan {
		if !worker.proceed(generation, next.id) {
			return files, bytes, 0, ErrCanceled
		}
		if item.skipped {
			if details != nil {
				details.skipWithReason(files, item.skipReason)
				worker.changed()
			}
			if skipped != nil {
				skipped.Files++
			}
			files++
			worker.setProgress(next.id, files, bytes, 0)
			continue
		}
		localPath := next.local
		if rootIsDirectory && item.relative != "." {
			localPath, err = joinLocalWithin(next.local, worker.localRelative(item.relative))
			if err != nil {
				return files, bytes, 0, err
			}
		}
		if item.directory {
			existing, info, err := ensureLocalDirectory(localPath, item.mode)
			if err != nil {
				return files, bytes, 0, err
			}
			if item.relative != "." {
				mode := item.mode
				if existing {
					mode = info.Mode()
				}
				dirModes = append(dirModes, directoryMode{path: localPath, mode: mode})
			}
			continue
		}
		if item.link != "" {
			deferredLinks = append(deferredLinks, deferredLocalLink{
				localPath: localPath,
				relative:  worker.localRelative(item.relative),
				target:    worker.localRelative(item.link),
			})
			continue
		}
		if details != nil {
			details.start(files)
			worker.changed()
		}
		written, received, fileSkipped, dlErr := worker.scpDownloadFile(remote, item, localPath, next, generation, files, bytes, wireBytes, maxTotalSize)
		bytes += written
		wireBytes += received
		if fileSkipped {
			if details != nil {
				details.skip(files)
				worker.changed()
			}
			if skipped != nil {
				skipped.Files++
				skipped.Bytes += written
			}
		} else if details != nil {
			dlErr = worker.finishTransferFile(generation, next.id, details, files, dlErr)
		}
		if dlErr != nil {
			return files, bytes, 0, dlErr
		}
		files++
		worker.setProgress(next.id, files, bytes, 0)
	}
	for _, link := range deferredLinks {
		if !worker.proceed(generation, next.id) {
			return files, bytes, 0, ErrCanceled
		}
		if err := putLocalLink(link.localPath, link.target, next.policy); err != nil {
			if details != nil {
				details.appendFailed(link.relative, err.Error())
				worker.changed()
			}
			return files, bytes, 0, err
		}
	}
	return files, bytes, 0, nil
}

func (worker *Worker) scpDownloadFile(remote *scpRemote, item remotePlanItem, localPath string, next request, generation uint64, filesDone int, bytesBefore, wireBytesUsed, maxTotalSize int64) (written, wireBytes int64, fileSkipped bool, err error) {
	if !worker.proceed(generation, next.id) {
		return 0, 0, false, ErrCanceled
	}
	finalInfo, finalExists, err := localLstat(localPath)
	if err != nil {
		return 0, 0, false, err
	}
	if finalExists {
		switch {
		case finalInfo.Mode()&os.ModeSymlink != 0:
			return 0, 0, false, fmt.Errorf("%w: %s", ErrSymbolicLink, localPath)
		case finalInfo.IsDir() || next.policy == ExistingFail:
			return 0, 0, false, &ConflictError{Path: localPath}
		case next.policy == ExistingSkip:
			worker.setProgress(next.id, filesDone, bytesBefore+item.size, 0)
			return item.size, 0, true, nil
		}
	}
	downloader := &scpFileDownloader{
		worker:       worker,
		next:         next,
		generation:   generation,
		localPath:    localPath,
		filesDone:    filesDone,
		bytesBase:    bytesBefore,
		bytesUsed:    wireBytesUsed,
		maxTotalSize: maxTotalSize,
	}
	stats, err := remote.client.Download(item.remote, false, downloader)
	if err != nil {
		return downloader.written, downloader.written, false, err
	}
	return stats.Bytes, stats.Bytes, downloader.skipped, nil
}

func (d *scpFileDownloader) Dir(string, fs.FileMode, time.Time) error {
	return fmt.Errorf("scp: unexpected directory while downloading file %s", d.localPath)
}

func (d *scpFileDownloader) File(_ string, mode fs.FileMode, modTime time.Time, size int64) (scpclient.FileWriter, error) {
	if !d.worker.proceed(d.generation, d.next.id) {
		return nil, ErrCanceled
	}
	if d.maxTotalSize > 0 && (size < 0 || d.bytesUsed > d.maxTotalSize || size > d.maxTotalSize-d.bytesUsed) {
		return nil, fmt.Errorf("%w: %d bytes announced for %q", scpclient.ErrTooLarge, size, d.localPath)
	}
	local := d.localPath
	finalInfo, finalExists, err := localLstat(local)
	if err != nil {
		return nil, err
	}
	skip := false
	if finalExists {
		if err := d.next.downloadTarget.check(local, finalInfo); err != nil && d.next.policy != ExistingSkip {
			return nil, err
		}
		switch {
		case finalInfo.Mode()&os.ModeSymlink != 0:
			return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, local)
		case finalInfo.IsDir() || d.next.policy == ExistingFail:
			return nil, &ConflictError{Path: local}
		case d.next.policy == ExistingSkip:
			skip = true
		}
	}
	file := &scpLocalFile{d: d, final: local, mode: mode, modTime: modTime, size: size}
	if finalExists {
		// A file that is already here keeps its permissions; only a new one
		// takes the remote source's.
		file.mode = finalInfo.Mode()
	}
	if skip {
		file.skipped = true
		d.skipped = true
		return file, nil
	}
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return nil, err
	}
	partial := localPartialPath(local)
	if info, exists, err := localLstat(partial); err != nil {
		return nil, err
	} else if exists && (info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, partial)
	}
	file.partial = partial
	file.file, err = os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	return file, nil
}

type scpLocalFile struct {
	d       *scpFileDownloader
	final   string
	partial string
	file    *os.File
	mode    fs.FileMode
	modTime time.Time
	size    int64
	written int64
	skipped bool
}

func (f *scpLocalFile) Write(p []byte) (int, error) {
	if !f.d.worker.proceed(f.d.generation, f.d.next.id) {
		return 0, ErrCanceled
	}
	count := len(p)
	if !f.skipped {
		var err error
		if count, err = f.file.Write(p); err != nil {
			return count, err
		}
	}
	f.written += int64(count)
	f.d.written = f.written
	f.d.worker.setProgress(f.d.next.id, f.d.filesDone, f.d.bytesBase+f.written, 0)
	return count, nil
}

func (f *scpLocalFile) Commit() error {
	d := f.d
	if f.skipped {
		return nil
	}
	file := f.file
	f.file = nil
	if err := file.Sync(); err != nil {
		file.Close()
		_ = os.Remove(f.partial)
		return err
	}
	if err := file.Chmod(f.mode.Perm()); err != nil {
		file.Close()
		_ = os.Remove(f.partial)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(f.partial)
		return err
	}
	if err := d.next.downloadTarget.commit(f.partial, f.final); err != nil {
		_ = os.Remove(f.partial)
		return err
	}
	if d.worker.preserveTimes() && !f.modTime.IsZero() {
		_ = os.Chtimes(f.final, f.modTime, f.modTime)
	}
	return nil
}

func (f *scpLocalFile) Abort() {
	if f.file != nil {
		f.file.Close()
		f.file = nil
		_ = os.Remove(f.partial)
	}
}

func (worker *Worker) scpUpload(remote *scpRemote, next request, generation uint64, skipped *UploadSkips) (files int, bytes int64, resumed int64, err error) {
	if next.local == "" || next.remote == "" {
		return 0, 0, 0, fmt.Errorf("scp: upload requires local and remote paths")
	}
	symlinkMode := worker.getSymlinkMode()
	info, plan, err := planLocal(next.local, next.recursive, symlinkMode)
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
	target := path.Clean(next.remote)
	parent, name := path.Dir(target), path.Base(target)
	if name == "/" || name == "." {
		return 0, 0, 0, fmt.Errorf("scp: cannot upload to %s", next.remote)
	}
	if len(plan) == 1 && plan[0].relative == "." && plan[0].link != "" {
		worker.setTotals(next.id, 1, 0)
		remoteTarget, targetErr := worker.remoteRelative(plan[0].link)
		if targetErr != nil {
			return 0, 0, 0, targetErr
		}
		if err := putRemoteLink(remote, target, remoteTarget, next.policy); err != nil {
			return 0, 0, 0, err
		}
		worker.setProgress(next.id, 1, 0, 0)
		return 1, 0, 0, nil
	}
	totalFiles, totalBytes := planTotals(plan)
	worker.setTotals(next.id, totalFiles, totalBytes)
	var details *TransferFiles
	var fileIndexes map[string]int
	if info.IsDir() {
		paths := localTransferPaths(plan, totalFiles)
		fileIndexes = make(map[string]int, len(paths))
		for i, relative := range paths {
			fileIndexes[relative] = i
		}
		details = worker.beginTransferFiles(next.id, paths)
	}
	// The remote scp sink applies the mode carried in each record when -p is
	// on, so an existing file or folder would take the source's. Record what
	// the destination had and put it back once the records have gone out;
	// entries the upload creates keep the source mode. A local source without
	// Unix bits uploads without -p instead, which leaves existing modes and new
	// entries to the sink's own defaults.
	sourceModes := localPermissionBits()
	type existingMode struct {
		path string
		mode os.FileMode
	}
	var restoreModes []existingMode
	if existing, statErr := remote.Lstat(target); statErr == nil {
		switch {
		case existing.Mode()&os.ModeSymlink != 0:
			return 0, 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, target)
		case existing.IsDir() != info.IsDir():
			return 0, 0, 0, &ConflictError{Path: target}
		case next.policy == ExistingFail:
			return 0, 0, 0, &ConflictError{Path: target, source: info, destination: existing}
		case next.policy == ExistingSkip:
			worker.setProgress(next.id, totalFiles, totalBytes, totalBytes)
			return totalFiles, totalBytes, totalBytes, nil
		}
		if sourceModes {
			restoreModes = append(restoreModes, existingMode{target, existing.Mode()})
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return 0, 0, 0, statErr
	}
	defer func() {
		// Deepest first, so restoring a folder that cannot be searched does
		// not keep its children from being restored too.
		for index := len(restoreModes) - 1; index >= 0; index-- {
			entry := restoreModes[index]
			_ = remote.Chmod(entry.path, entry.mode.Perm())
		}
	}()
	reader := func(file io.Reader) io.Reader {
		return &cancelReader{worker: worker, reader: file, generation: generation, id: next.id, onRead: func(count int) {
			bytes += int64(count)
			worker.setProgress(next.id, files, bytes, 0)
		}}
	}
	// The scp protocol has no link record, so the links of a folder are made
	// with ln once the folder is there.
	type scpLink struct{ remote, target string }
	var links []scpLink
	upload := remote.client.Upload
	if !sourceModes {
		upload = remote.client.UploadWithoutAttributes
	}
	rootLocal := next.local
	if len(plan) == 1 && plan[0].relative == "." && plan[0].local != "" {
		rootLocal = plan[0].local
	} else if info.IsDir() && symlinkMode == SymlinkFollow {
		if linfo, lerr := os.Lstat(next.local); lerr == nil {
			if _, isLink, _ := ReadLocalLink(next.local, linfo); isLink {
				if resolved, _, resolveErr := resolveLocalTarget(next.local); resolveErr == nil {
					rootLocal = resolved
				}
			}
		}
	}
	markSkipped := func(relSlash, reason string) {
		if details != nil && relSlash != "" {
			if idx, ok := fileIndexes[relSlash]; ok {
				details.skipWithReason(idx, reason)
				worker.changed()
			}
		}
		if skipped != nil {
			skipped.Files++
		}
		files++
		worker.setProgress(next.id, files, bytes, 0)
	}
	err = upload(parent, info.IsDir(), func(sender *scpclient.Sender) error {
		var sendFile func(local, relSlash, name string, info os.FileInfo, ancestors []string) error
		sendFile = func(local, relSlash, name string, info os.FileInfo, ancestors []string) error {
			if !worker.proceed(generation, next.id) {
				return ErrCanceled
			}
			modTime := time.Time{}
			if worker.preserveTimes() {
				modTime = info.ModTime()
			}
			if relSlash != "" {
				if text, isLink, linkErr := ReadLocalLink(local, info); isLink {
					switch symlinkMode {
					case SymlinkSkip:
						markSkipped(relSlash, "")
						return nil
					case SymlinkFollow:
						resolved, targetInfo, resolveErr := resolveLocalTarget(local)
						if resolveErr != nil {
							if isLocalBrokenLinkError(resolveErr) || errors.Is(resolveErr, ErrSymlinkLoop) {
								reason := ErrSymlinkBroken.Error()
								if errors.Is(resolveErr, ErrSymlinkLoop) {
									reason = ErrSymlinkLoop.Error()
								}
								markSkipped(relSlash, reason)
								return nil
							}
							return resolveErr
						}
						if targetInfo.IsDir() {
							if isLocalCycleTarget(ancestors, resolved) {
								markSkipped(relSlash, ErrSymlinkLoop.Error())
								return nil
							}
							local = resolved
							info = targetInfo
							ancestors = append(slices.Clone(ancestors), resolved)
						} else if !targetInfo.Mode().IsRegular() {
							markSkipped(relSlash, "")
							return nil
						} else {
							local = resolved
							info = targetInfo
						}
						if worker.preserveTimes() {
							modTime = info.ModTime()
						}
					default: // SymlinkPreserve
						if linkErr != nil {
							return linkErr
						}
						remoteRelative, err := worker.remoteRelative(relSlash)
						if err != nil {
							return err
						}
						destination, err := joinRemoteWithin(target, remoteRelative)
						if err != nil {
							return err
						}
						remoteTarget, err := remoteLinkTargetFromLocal(rootLocal, local, text, info)
						if err != nil {
							return err
						}
						if remoteTarget, err = worker.remoteRelative(remoteTarget); err != nil {
							return err
						}
						links = append(links, scpLink{remote: destination, target: remoteTarget})
						return nil
					}
				}
			}
			if sourceModes && relSlash != "" {
				remoteRelative, err := worker.remoteRelative(relSlash)
				if err != nil {
					return err
				}
				destination, err := joinRemoteWithin(target, remoteRelative)
				if err != nil {
					return err
				}
				if existing, statErr := remote.Lstat(destination); statErr == nil && existing.Mode()&os.ModeSymlink == 0 {
					restoreModes = append(restoreModes, existingMode{destination, existing.Mode()})
				}
			}
			if !info.IsDir() {
				if !info.Mode().IsRegular() {
					return fmt.Errorf("scp: unsupported local file type: %s", local)
				}
				var index int
				if details != nil {
					var known bool
					index, known = fileIndexes[relSlash]
					if known {
						details.start(index)
					} else {
						// The directory may have gained a file since the scan.
						index = details.appendRunning(relSlash)
					}
					worker.changed()
				}
				source, err := os.Open(local)
				if err == nil {
					defer source.Close()
					err = sender.File(name, info.Mode(), modTime, info.Size(), reader(source))
				}
				if details != nil {
					err = worker.finishTransferFile(generation, next.id, details, index, err)
				}
				if err != nil {
					return err
				}
				files++
				worker.setProgress(next.id, files, bytes, 0)
				return nil
			}
			if err := sender.EnterDir(name, info.Mode(), modTime); err != nil {
				return err
			}
			entries, err := os.ReadDir(local)
			if err != nil {
				return err
			}
			slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
			for _, entry := range entries {
				childInfo, err := entry.Info()
				if err != nil {
					return err
				}
				childName, err := worker.remoteRelative(entry.Name())
				if err != nil {
					return err
				}
				childRel := entry.Name()
				if relSlash != "" {
					childRel = relSlash + "/" + entry.Name()
				}
				childAncestors := ancestors
				if childInfo.IsDir() && childInfo.Mode()&os.ModeSymlink == 0 {
					childAncestors = append(slices.Clone(ancestors), filepath.Join(ancestors[len(ancestors)-1], entry.Name()))
				}
				if err := sendFile(filepath.Join(local, entry.Name()), childRel, childName, childInfo, childAncestors); err != nil {
					return err
				}
			}
			return sender.LeaveDir()
		}
		return sendFile(rootLocal, "", name, info, []string{canonicalLocalPath(rootLocal)})
	})
	if err != nil {
		return files, bytes, 0, err
	}
	for _, link := range links {
		if !worker.proceed(generation, next.id) {
			return files, bytes, 0, ErrCanceled
		}
		if err := putRemoteLink(remote, link.remote, link.target, next.policy); err != nil {
			return files, bytes, 0, err
		}
	}
	return files, bytes, 0, nil
}
