package sftpclient

import (
	"context"
	"os"
)

// ArchiveStage is nonzero only for a compressed transfer. The archive is private
// to an attempt, so its acknowledged bytes never describe a resumable source.
type ArchiveStage uint8

const (
	ArchivePacking ArchiveStage = iota + 1
	ArchiveUploading
	ArchiveDownloading
	ArchiveExtracting
)

type ArchiveCommand func(context.Context, string, int) ([]byte, error)

func (worker *Worker) setArchiveStage(id uint64, stage ArchiveStage) {
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		record.snapshot.ArchiveStage = stage
		record.snapshot.BytesPerSecond = 0
		if stage == 0 {
			record.snapshot.ArchiveFallback = false
			record.snapshot.BytesDone = 0
			record.snapshot.Resumed = 0
			record.snapshot.UploadConflict = nil
			record.snapshot.ConflictPath = ""
		}
	}
	worker.mu.Unlock()
	worker.changed()
}

type archiveReader struct {
	file   *os.File
	active func() bool
}

func (r archiveReader) Read(p []byte) (int, error) {
	if !r.active() {
		return 0, ErrCanceled
	}
	return r.file.Read(p)
}
