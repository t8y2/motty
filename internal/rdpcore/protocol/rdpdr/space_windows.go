//go:build windows

package rdpdr

import (
	"syscall"
	"unsafe"
)

var procGetDiskFreeSpaceExW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// diskSpace returns the size of the volume holding dir and the bytes free to
// this user on it. Motty.
func diskSpace(dir string) (total, free uint64, ok bool) {
	path, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, false
	}
	var available, size, totalFree uint64
	r, _, _ := procGetDiskFreeSpaceExW.Call(uintptr(unsafe.Pointer(path)),
		uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&totalFree)))
	if r == 0 {
		return 0, 0, false
	}
	return size, available, true
}

// canUnlink is left to the delete itself on Windows. Motty.
func canUnlink(string, string) bool { return true }
