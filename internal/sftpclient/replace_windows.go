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
func downloadFileInfo(path string, selected os.FileInfo) (os.FileInfo, int64, error) {
	if selected.Mode()&os.ModeSymlink != 0 {
		// With winsymlink=0 Lstat also reports junctions as symlinks.
		// The directory bit still describes the link itself.
		if data, ok := selected.Sys().(*syscall.Win32FileAttributeData); ok && data.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
			return nil, 0, ErrDownloadDirectory
		}
		return nil, 0, ErrDownloadSymlink
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, 0, err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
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
	// Lstat hides ModeDir for junctions. Check the directory bit on the
	// reparse point itself, without opening the directory it refers to.
	if basic.attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return nil, 0, ErrDownloadDirectory
	}
	if !info.Mode().IsRegular() {
		var tag struct{ attributes, value uint32 }
		if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
			return nil, 0, err
		}
		if err := checkDownloadReparse(path, info.Mode(), tag.attributes, tag.value); err != nil {
			return nil, 0, err
		}
	}
	return info, basic.changed, nil
}

func checkDownloadReparse(path string, mode os.FileMode, attributes, tag uint32) error {
	if mode.Type() == os.ModeIrregular && attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		// Windows reports a WSL symlink as an irregular file.
		const lxSymlink = 0xa000001d // IO_REPARSE_TAG_LX_SYMLINK
		if tag == lxSymlink {
			return ErrDownloadSymlink
		}
		if downloadDataTag(tag) {
			return nil
		}
	}
	return fmt.Errorf("sftp: %s is not a regular file", path)
}

// WOF and CLOUD through CLOUD_F can represent data files even when Go
// reports ModeIrregular. Do not extend this to arbitrary reparse points.
func downloadDataTag(tag uint32) bool {
	const (
		wof   = 0x80000017
		cloud = 0x9000001a
	)
	return tag == wof || tag&^0xf000 == cloud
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
