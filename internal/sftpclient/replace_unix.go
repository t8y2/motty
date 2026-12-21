//go:build !windows

package sftpclient

import (
	"os"
	"path/filepath"
)

func downloadFileInfo(_ string, info os.FileInfo) (os.FileInfo, int64, error) {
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
