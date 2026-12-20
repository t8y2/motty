package workbench

import (
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Read only the stored path. Never Resolve a link (which can search for a
// missing target or contact a share), launch it or use its arguments.
func localShortcutDirectory(location string) string {
	if !strings.EqualFold(filepath.Ext(location), ".lnk") || !localShortcutPath(location, false) {
		return ""
	}
	name, err := windows.UTF16PtrFromString(location)
	if err != nil {
		return ""
	}
	var raw [32768]uint16
	if !withShellLink(func(link, file *shellLinkInterface) bool {
		return file.call(5 /* Load */, uintptr(unsafe.Pointer(name)), 0 /* STGM_READ */) &&
			link.call(3 /* GetPath */, uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)), 0, 4 /* SLGP_RAWPATH */)
	}) {
		return ""
	}
	target := filepath.Clean(windows.UTF16ToString(raw[:]))
	if !localShortcutPath(target, true) {
		return ""
	}
	return target
}

// Reject UNC and device paths, mapped drives and reparse points. Check each
// component before descending so a local-looking path cannot lead to a share.
func localShortcutPath(name string, directory bool) bool {
	if len(name) < 3 || name[1] != ':' || !validLocalDirectory(name) {
		return false
	}
	if c := name[0]; !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
		return false
	}
	root, err := windows.UTF16PtrFromString(name[:3])
	if err != nil {
		return false
	}
	switch windows.GetDriveType(root) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK, windows.DRIVE_CDROM:
	default:
		return false
	}
	for end := 3; end <= len(name); end++ {
		if end != len(name) && name[end] != filepath.Separator {
			continue
		}
		part, err := windows.UTF16PtrFromString(name[:end])
		if err != nil {
			return false
		}
		attr, err := windows.GetFileAttributes(part)
		if err != nil || attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
		if end == len(name) {
			return (attr&windows.FILE_ATTRIBUTE_DIRECTORY != 0) == directory
		}
	}
	return false
}

var (
	createShellLink = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	shellLinkClass  = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	shellLinkIID    = windows.GUID{Data1: 0x000214f9, Data4: shellLinkClass.Data4}
	persistFileIID  = windows.GUID{Data1: 0x0000010b, Data4: shellLinkClass.Data4}
)

type shellLinkInterface struct {
	vtable *[21]uintptr
}

//go:uintptrescapes
func (obj *shellLinkInterface) call(method int, args ...uintptr) bool {
	result, _, _ := syscall.SyscallN(obj.vtable[method], append([]uintptr{uintptr(unsafe.Pointer(obj))}, args...)...)
	return int32(result) == 0
}

func withShellLink(use func(link, file *shellLinkInterface) bool) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) { // S_FALSE
		return false
	}
	defer windows.CoUninitialize()
	var link, file *shellLinkInterface
	status, _, _ := createShellLink.Call(uintptr(unsafe.Pointer(&shellLinkClass)), 0, 1, /* CLSCTX_INPROC_SERVER */
		uintptr(unsafe.Pointer(&shellLinkIID)), uintptr(unsafe.Pointer(&link)))
	if int32(status) != 0 {
		return false
	}
	defer link.call(2 /* Release */)
	if !link.call(0 /* QueryInterface */, uintptr(unsafe.Pointer(&persistFileIID)), uintptr(unsafe.Pointer(&file))) {
		return false
	}
	defer file.call(2 /* Release */)
	return use(link, file)
}
