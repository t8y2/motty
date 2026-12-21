package sftpclient

import (
	"errors"
	"fmt"
	"os"
)

// DownloadTarget records what occupied a Save As path when the application
// asked about it. A nil target leaves the existing transfer policy alone.
type DownloadTarget struct {
	info       os.FileInfo
	changeTime int64
}

// CaptureDownloadTarget records the file before the prompt opens. The zero
// value requires a free name, including when Keep Both selects a numbered copy.
func CaptureDownloadTarget(path string, info os.FileInfo) (*DownloadTarget, error) {
	if info == nil {
		return &DownloadTarget{}, nil
	}
	if info.IsDir() {
		return nil, ErrDownloadDirectory
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, path)
	}
	file, changed, err := downloadFileInfo(path, info)
	if err != nil {
		return nil, err
	}
	return &DownloadTarget{file, changed}, nil
}

func (target *DownloadTarget) check(path string, current os.FileInfo) error {
	if target == nil {
		return nil
	}
	now, err := CaptureDownloadTarget(path, current)
	if err != nil {
		return err
	}
	before, after := target.info, now.info
	if before != nil && after != nil && os.SameFile(before, after) && target.changeTime == now.changeTime &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime()) {
		return nil
	}
	kind := DestinationExists
	switch {
	case current == nil:
		kind = DestinationRemoved
	case before != nil:
		kind = DestinationChanged
	}
	return &ConflictError{Path: path, kind: kind, downloadTarget: now}
}

func (target *DownloadTarget) commit(partial, final string) error {
	if target == nil {
		return replaceLocalFile(partial, final)
	}
	if target.info == nil {
		// Publish without replacement in one filesystem operation. A name
		// free when the transfer started may now belong to another file.
		if err := createLocalFile(partial, final); !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	info, _, err := localLstat(final)
	if err != nil {
		return err
	}
	// Replacement has no atomic compare-and-swap. Recheck immediately
	// before the rename without locking the file while the transfer runs.
	if err := target.check(final, info); err != nil {
		return err
	}
	return replaceLocalFile(partial, final)
}
