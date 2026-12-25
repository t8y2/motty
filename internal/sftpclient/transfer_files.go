package sftpclient

import (
	"errors"
	"path"
	"sync"
)

// TransferFileDetail is a file's progress within one directory transfer.
type TransferFileDetail struct {
	Path  string // relative to the transferred folder, with slash separators
	State TransferState
	Error string
}

// TransferFiles records one attempt. Snapshots share the table, including
// after the worker closes, and readers copy only the rows they display.
type TransferFiles struct {
	mu     sync.RWMutex
	paths  []string
	states []TransferState
	errors map[int]string
}

func localTransferPaths(plan []localPlanItem, count int) []string {
	paths := make([]string, 0, count)
	for _, item := range plan {
		if !item.directory && item.link == "" && !item.skipped {
			paths = append(paths, item.relative)
		}
	}
	for _, item := range plan {
		if item.skipped {
			paths = append(paths, item.relative)
		}
	}
	return paths
}

func (worker *Worker) appendRemoteFilePaths(paths []string, plan []remotePlanItem, prefix string) []string {
	for _, item := range plan {
		if !item.directory && item.link == "" {
			name := item.relative
			if prefix != "" {
				name = path.Join(prefix, name)
			}
			paths = append(paths, worker.localRelative(name))
		}
	}
	return paths
}

func (files *TransferFiles) Len() int {
	if files == nil {
		return 0
	}
	files.mu.RLock()
	defer files.mu.RUnlock()
	return len(files.paths)
}

func (files *TransferFiles) At(index int) (TransferFileDetail, bool) {
	if files == nil {
		return TransferFileDetail{}, false
	}
	files.mu.RLock()
	defer files.mu.RUnlock()
	if index < 0 || index >= len(files.paths) {
		return TransferFileDetail{}, false
	}
	state := files.states[index]
	if state == 0 {
		state = TransferQueued
	}
	return TransferFileDetail{Path: files.paths[index], State: state, Error: files.errors[index]}, true
}

func (worker *Worker) beginTransferFiles(id uint64, paths []string) *TransferFiles {
	files := &TransferFiles{paths: paths, states: make([]TransferState, len(paths))}
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		record.snapshot.Files = files
	}
	worker.mu.Unlock()
	worker.changed()
	return files
}

// SCP discovers new files from the stream or a directory that changed after scanning.
func (files *TransferFiles) appendRunning(path string) int {
	files.mu.Lock()
	defer files.mu.Unlock()
	index := len(files.paths)
	files.paths = append(files.paths, path)
	files.states = append(files.states, TransferRunning)
	return index
}

// appendFailed records a failed entry (for example a symbolic link that could
// not be created locally in Preserve mode) in the transfer detail table.
func (files *TransferFiles) appendFailed(path, errText string) int {
	files.mu.Lock()
	defer files.mu.Unlock()
	index := len(files.paths)
	files.paths = append(files.paths, path)
	files.states = append(files.states, TransferFailed)
	if errText != "" {
		if files.errors == nil {
			files.errors = make(map[int]string)
		}
		files.errors[index] = errText
	}
	return index
}

func (files *TransferFiles) start(index int) {
	files.mu.Lock()
	files.states[index] = TransferRunning
	delete(files.errors, index)
	files.mu.Unlock()
}

func (files *TransferFiles) skip(index int) {
	files.skipWithReason(index, "")
}

func (files *TransferFiles) skipWithReason(index int, reason string) {
	files.mu.Lock()
	files.states[index] = TransferSkipped
	if reason != "" {
		if files.errors == nil {
			files.errors = make(map[int]string)
		}
		files.errors[index] = reason
	}
	files.mu.Unlock()
}

func (files *TransferFiles) finish(index int, err error) {
	files.mu.Lock()
	defer files.mu.Unlock()
	switch {
	case err == nil:
		files.states[index] = TransferCompleted
	case errors.Is(err, ErrCanceled):
		files.states[index] = TransferCanceled
	case errors.Is(err, ErrInterrupted):
		files.states[index] = TransferInterrupted
	default:
		files.states[index] = TransferFailed
		if files.errors == nil {
			files.errors = make(map[int]string)
		}
		files.errors[index] = err.Error()
	}
}

// Settle the file against the same locked transfer state that cancellation
// updates, before exposing a terminal file state to snapshot readers.
func (worker *Worker) finishTransferFile(generation, id uint64, files *TransferFiles, index int, err error) error {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if err != nil {
		record := worker.transferLocked(id)
		switch {
		case record != nil && record.interrupted:
			err = ErrInterrupted
		case record != nil && record.snapshot.State == TransferCanceled:
			err = ErrCanceled
		case worker.generation != generation && !errors.Is(err, ErrUploadFinalizeTimeout):
			err = ErrCanceled
		}
	}
	files.finish(index, err)
	return err
}
