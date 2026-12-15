package sftpclient

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
)

func nextRemoteFreeName(client transferRemote, target string) (string, error) {
	dir, name := path.Split(path.Clean(target))
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("sftp: cannot number destination %q", target)
	}
	_, err := client.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return target, nil
	}
	if err != nil {
		return "", err
	}
	for number := 1; number <= 1000; number++ {
		candidate := dir + NumberedCopyName(name, number)
		_, err := client.Lstat(candidate)
		if err == nil {
			continue
		}
		if errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		}
		return "", err
	}
	return "", fmt.Errorf("sftp: no free numbered name for %s", name)
}

// NumberedCopyName adds the copy number before the file's last extension.
// A lone leading dot is part of the name, as in ".env (1)".
func NumberedCopyName(name string, number int) string {
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), number, ext)
}

func (worker *Worker) uploadKeepBoth(client Remote, next request, generation uint64, result *Result) {
	server, ok := client.(interface {
		Lstat(string) (os.FileInfo, error)
	})
	if !ok {
		result.Err = fmt.Errorf("sftp: cannot check the destination for a numbered copy")
		return
	}
	dir, name := path.Split(path.Clean(next.remote))
	if name == "" || name == "." || name == ".." {
		result.Err = fmt.Errorf("sftp: cannot number destination %q", next.remote)
		return
	}
	next.policy = ExistingFail
	for number := 1; number <= 1000; number++ {
		if worker.stopped(generation, next.id) {
			result.Err = ErrCanceled
			return
		}
		candidate := dir + NumberedCopyName(name, number)
		_, err := server.Lstat(candidate)
		if err == nil {
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			result.Err = err
			return
		}
		if !worker.reserveUploadCopy(next.id, candidate) {
			continue
		}
		next.remote, result.Path = candidate, candidate
		result.Files, result.Bytes, result.Resumed, result.Err = worker.upload(client, next, generation, &result.Skipped)
		taken := errors.Is(result.Err, ErrDestinationExists) || errors.Is(result.Err, os.ErrExist)
		if errors.Is(result.Err, ErrSymbolicLink) {
			// ExistingFail also rejects symlinks in the source or partial path.
			// Advance only when the numbered destination itself appeared.
			_, statErr := server.Lstat(candidate)
			taken = statErr == nil
		}
		if !taken {
			return
		}
		// Another uploader took the name before ExistingFail could use it.
		worker.resetTransferProgress(next.id)
	}
	result.Err = fmt.Errorf("sftp: no free numbered name for %s", name)
}

// reserveUploadCopy also checks the other uploads on this worker: a queued or
// running transfer may have claimed a path that does not exist on the server yet.
// Compare case-insensitively because the remote filesystem may do the same.
func (worker *Worker) reserveUploadCopy(id uint64, candidate string) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	cleaned := path.Clean(candidate)
	for i := range worker.transfers {
		other := &worker.transfers[i]
		if other.snapshot.ID != id && other.snapshot.Operation == OperationUpload && !other.settled &&
			strings.EqualFold(path.Clean(other.snapshot.Destination), cleaned) {
			return false
		}
	}
	worker.transferLocked(id).snapshot.Destination = candidate
	return true
}
