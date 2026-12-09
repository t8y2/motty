package workbench

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"motty/internal/zmodem"
)

// A staged receive discards its temporary file on Close. Only a matching
// ZEOF calls Commit, including for an empty file or one of unknown size.
type stagedSZFile struct {
	*os.File
	target *folderTarget
	info   zmodem.FileInfo
	final  string
}

func (target *folderTarget) stageSZFile(info zmodem.FileInfo) (io.WriteCloser, error) {
	if !filepath.IsLocal(info.Name) || info.Name == "." || filepath.Base(info.Name) != info.Name {
		return nil, fmt.Errorf("invalid download name %q", info.Name)
	}
	final := filepath.Join(target.dir, info.Name)
	mode := os.FileMode(0o644)
	existing, err := os.Lstat(final)
	if err == nil {
		if !existing.Mode().IsRegular() {
			return nil, fmt.Errorf("destination is not a regular file: %s", final)
		}
		mode = existing.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// O_EXCL keeps concurrent receives from sharing a partial. OpenFile
	// applies the process umask just as it does for a numbered download.
	temp, err := os.OpenFile(filepath.Join(target.dir, ".motty-sz-"+rand.Text()), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode|0o200)
	if err != nil {
		return nil, err
	}
	file := &stagedSZFile{File: temp, target: target, info: info, final: final}
	if existing != nil && runtime.GOOS != "windows" {
		// Retain permissions of an existing build artifact across the rename.
		if err := temp.Chmod(mode); err != nil {
			file.Close()
			return nil, err
		}
	}
	return file, nil
}

func (f *stagedSZFile) Close() error {
	return errors.Join(f.File.Close(), os.Remove(f.Name()))
}

func (f *stagedSZFile) Commit() (err error) {
	defer func() {
		if err != nil {
			f.File.Close()
			os.Remove(f.Name())
		}
	}()
	if f.info.Size >= 0 {
		stat, err := f.Stat()
		if err != nil {
			return err
		}
		if stat.Size() != f.info.Size {
			return fmt.Errorf("received %d bytes, expected %d", stat.Size(), f.info.Size)
		}
	}
	if !f.info.ModTime.IsZero() {
		_ = os.Chtimes(f.Name(), f.info.ModTime, f.info.ModTime)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.File.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), f.final); err != nil {
		return err
	}
	f.target.committed = f.final
	return nil
}
