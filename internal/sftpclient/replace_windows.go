//go:build windows

package sftpclient

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	moveFileReplaceExisting = 0x1
	moveFileWriteThrough    = 0x8
)

var moveFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

// Lstat resolves the file ID lazily on Windows. Get the identity and change
// time from one handle now, including edits that restored the write time.
func downloadFileInfo(path string, _ os.FileInfo) (os.FileInfo, int64, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, 0, err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, 0, err
	}
	file := os.NewFile(uintptr(h), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	// FILE_BASIC_INFO is aligned to eight bytes even on 32-bit Windows.
	var basic struct {
		created, accessed, written, changed int64
		attributes, padding                 uint32
	}
	if err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return nil, 0, err
	}
	return info, basic.changed, nil
}

func replaceLocalFile(source, destination string) error {
	return moveLocalFile(source, destination, moveFileReplaceExisting|moveFileWriteThrough)
}

func createLocalFile(source, destination string) error {
	return moveLocalFile(source, destination, moveFileWriteThrough)
}

func moveLocalFile(source, destination string, flags uintptr) error {
	from, err := syscall.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	ok, _, callErr := moveFileEx.Call(
		uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)),
		flags,
	)
	if ok == 0 {
		return fmt.Errorf("sftp: atomically replace local file: %w", callErr)
	}
	return nil
}
