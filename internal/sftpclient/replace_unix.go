//go:build !windows

package sftpclient

import (
	"fmt"
	"os"
	"path/filepath"
)

func downloadFileInfo(path string, info os.FileInfo) (os.FileInfo, int64, error) {
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, 0, ErrDownloadSymlink
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("sftp: %s is not a regular file", path)
	}
	return info, 0, nil
}

func createLocalFile(source, destination string) error {
	if err := os.Link(source, destination); err != nil {
		return err
	}
	return os.Remove(source)
}

func replaceLocalFile(source, destination string) error {
	if err := os.Rename(source, destination); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(destination))
	if err != nil {
		return nil
	}
	defer directory.Close()
	_ = directory.Sync()
	return nil
}
