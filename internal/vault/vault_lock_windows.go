//go:build windows

package vault

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func lockVaultPath(path string) (func(), error) {
	unlockMem := lockPathInProcess(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		unlockMem()
		return nil, err
	}
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		unlockMem()
		return nil, err
	}
	var overlapped windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &overlapped); err != nil {
		_ = file.Close()
		unlockMem()
		return nil, err
	}
	return func() {
		var unlockOverlapped windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &unlockOverlapped)
		_ = file.Close()
		unlockMem()
	}, nil
}
