//go:build !js

package sftpsync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ErrMergeQueueFull is returned by StageRemoteWrite when the pending merge
// queue is at capacity and new remote uploads must back off.
var ErrMergeQueueFull = errors.New("sftpsync: pending merge queue is full")

// PendingUpload identifies one acknowledged remote upload durably persisted in
// a PendingSpool directory until its merge succeeds.
type PendingUpload struct {
	Path string
	Stat RemoteStat
}

// PendingSpool durably persists acknowledged remote uploads in FIFO order under
// a dedicated directory so neither process restarts nor subsequent uploads can
// discard unmerged peer snapshots.
type PendingSpool struct {
	dir        string
	syncDirFn  func(string) error // optional test hook; defaults to syncDir
	dirTracker dirSyncTracker

	mu      sync.Mutex
	nextSeq uint64
}

func (s *PendingSpool) syncDirPath(dir string) error {
	if s.syncDirFn != nil {
		return s.syncDirFn(dir)
	}
	return syncDir(dir)
}

func (s *PendingSpool) syncDirectory() error {
	return s.syncDirPath(s.dir)
}

// dirSyncTracker ensures a directory exists and makes the full directory chain
// durable across both same-process retries and process restarts before
// acknowledging writes inside it.
type dirSyncTracker struct {
	mu     sync.Mutex
	synced bool
}

func (t *dirSyncTracker) ensure(dir string, syncFn func(string) error) error {
	clean := filepath.Clean(dir)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.synced {
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			return nil
		}
		t.synced = false
	}

	// Collect any missing directory components from clean upward.
	var missing []string
	cur := clean
	for {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			break
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	existingAnchor := cur

	// Sync all pre-existing ancestors above existingAnchor (or above clean when
	// all levels already exist on disk) on the same filesystem top-down. This
	// guarantees that even after a restart following a partial multi-level
	// creation where directories remain on disk, the full ancestor chain is
	// fsynced before acknowledging any upload.
	var ancestors []string
	startAncestor := filepath.Dir(existingAnchor)
	if len(missing) == 0 {
		startAncestor = filepath.Dir(clean)
	}
	if startAncestor != existingAnchor && sameDevice(startAncestor, existingAnchor) {
		for p := startAncestor; ; {
			ancestors = append(ancestors, p)
			next := filepath.Dir(p)
			if next == p || !sameDevice(next, existingAnchor) {
				break
			}
			p = next
		}
	}
	if syncFn != nil {
		for i := len(ancestors) - 1; i >= 0; i-- {
			anc := ancestors[i]
			if err := syncFn(anc); err != nil {
				if anc != startAncestor && isIgnorableAncestorSyncErr(err) {
					continue
				}
				return err
			}
		}
	}

	// Create missing directory levels one by one (top-down), fsyncing each
	// parent immediately before descending so a failed parent sync never leaves
	// deeper un-synced levels behind.
	for i := len(missing) - 1; i >= 0; i-- {
		target := missing[i]
		parent := filepath.Dir(target)
		if err := os.Mkdir(target, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if parent != target && syncFn != nil {
			if err := syncFn(parent); err != nil {
				_ = os.Remove(target)
				return err
			}
		}
	}

	t.synced = true
	return nil
}

// NewPendingSpool creates a spool backed by dir.
func NewPendingSpool(dir string) *PendingSpool {
	return &PendingSpool{dir: dir}
}

// Load reads any pending .mottybak files already persisted in dir in strict
// FIFO order and advances the sequence counter past the highest existing entry.
func (s *PendingSpool) Load() ([]PendingUpload, error) {
	if s == nil || s.dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".mottybak") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	var items []PendingUpload
	var maxSeq uint64
	for _, name := range names {
		full := filepath.Join(s.dir, name)
		info, statErr := os.Stat(full)
		if statErr != nil || info.IsDir() || info.Size() <= 0 || info.Size() > MaxBytes {
			continue
		}
		seq, mtime := parseSpoolFilename(name)
		if seq > maxSeq {
			maxSeq = seq
		}
		if mtime == 0 {
			mtime = info.ModTime().Unix()
		}
		items = append(items, PendingUpload{
			Path: full,
			Stat: RemoteStat{Size: info.Size(), ModTime: mtime},
		})
	}
	s.mu.Lock()
	if maxSeq > s.nextSeq {
		s.nextSeq = maxSeq
	}
	s.mu.Unlock()
	return items, nil
}

// Stage writes data atomically (Write + fsync + Rename + dir fsync) to a new
// FIFO file in the spool directory. The returned rollback deletes the staged
// file if the caller later aborts the commit.
func (s *PendingSpool) Stage(data []byte, stat RemoteStat) (PendingUpload, func(), error) {
	if s == nil || s.dir == "" {
		return PendingUpload{Stat: stat}, nil, nil
	}
	if err := s.dirTracker.ensure(s.dir, s.syncDirPath); err != nil {
		return PendingUpload{}, nil, err
	}
	s.mu.Lock()
	s.nextSeq++
	seq := s.nextSeq
	s.mu.Unlock()

	tmp, err := os.CreateTemp(s.dir, ".pending-*.tmp")
	if err != nil {
		return PendingUpload{}, nil, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return PendingUpload{}, nil, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return PendingUpload{}, nil, err
	}
	if err := tmp.Close(); err != nil {
		return PendingUpload{}, nil, err
	}
	finalName := fmt.Sprintf("%020d-%d.mottybak", seq, stat.ModTime)
	finalPath := filepath.Join(s.dir, finalName)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return PendingUpload{}, nil, err
	}
	cleanup = false
	if err := s.syncDirectory(); err != nil {
		_ = os.Remove(finalPath)
		return PendingUpload{}, nil, err
	}
	item := PendingUpload{
		Path: finalPath,
		Stat: RemoteStat{Size: int64(len(data)), ModTime: stat.ModTime},
	}
	rollback := func() {
		_ = os.Remove(finalPath)
		_ = s.syncDirectory()
	}
	return item, rollback, nil
}

// Read loads the spooled upload bytes from disk.
func (s *PendingSpool) Read(item PendingUpload) ([]byte, error) {
	return os.ReadFile(item.Path)
}

// Remove deletes a successfully merged upload from the spool directory and
// syncs the directory entry so a crash does not resurrect it.
func (s *PendingSpool) Remove(item PendingUpload) error {
	if item.Path == "" {
		return nil
	}
	err := os.Remove(item.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.syncDirectory()
}

func parseSpoolFilename(name string) (seq uint64, mtime int64) {
	stem := strings.TrimSuffix(name, ".mottybak")
	seqStr, mtimeStr, ok := strings.Cut(stem, "-")
	if !ok {
		return 0, 0
	}
	seq, _ = strconv.ParseUint(seqStr, 10, 64)
	mtime, _ = strconv.ParseInt(mtimeStr, 10, 64)
	return seq, mtime
}
